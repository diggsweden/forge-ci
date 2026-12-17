// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
)

// NPMName includes the disposable repository ID because Forgejo's
// namespace belongs to the owner, not to the repository.
func NPMName(forge string, repo Repo) string {
	name := fmt.Sprintf("fci-module-%d", repo.ID)
	if forge == "forgejo" {
		return "@" + strings.ToLower(repo.Owner) + "/" + name
	}

	return name
}

type registryPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// OwnerPackage identifies one disposable version, separate from repo cleanup.
type OwnerPackage struct {
	driver                               *ForgejoDriver
	endpoint, owner, kind, name, version string
}

func (d *ForgejoDriver) ownerPackage(repo Repo, kind, name, version string) OwnerPackage {
	endpoint := strings.TrimRight(d.endpoint.APIBaseURL, "/") + "/packages/" + url.PathEscape(repo.Owner) + "/" + kind + "/" + url.PathEscape(name) + "/" + url.PathEscape(version)

	return OwnerPackage{d, endpoint, repo.Owner, kind, name, version}
}

// Coordinate is safe for recovery logs; never print the client or request URL.
func (p OwnerPackage) Coordinate() string {
	return fmt.Sprintf("owner=%s type=%s name=%s version=%s", p.owner, p.kind, p.name, p.version)
}

// MavenGroup isolates simultaneous Maven releases under the same owner.
func MavenGroup(repo Repo) string { return fmt.Sprintf("se.digg.e2e.r%d", repo.ID) }

// MavenPackage selects the exact release coordinate for this fixture.
func (d *ForgejoDriver) MavenPackage(repo Repo) OwnerPackage {
	return d.ownerPackage(repo, "maven", MavenGroup(repo)+":e2e-maven-lib", "0.1.0")
}

// GradlePackage selects the Maven coordinate of the disposable Java library.
func (d *ForgejoDriver) GradlePackage(repo Repo) OwnerPackage {
	return d.ownerPackage(repo, "maven", "org.example.fixture:hello-gradle-library", fmt.Sprintf("0.1.%d", repo.ID))
}

// NPMPackage selects the owner-scoped npm fixture.
func (d *ForgejoDriver) NPMPackage(repo Repo) OwnerPackage {
	return d.ownerPackage(repo, "npm", NPMName(d.Name(), repo), "0.1.0")
}

// SnapshotPackage selects one image tag under the scratch repository name.
func (d *ForgejoDriver) SnapshotPackage(repo Repo, tag string) OwnerPackage {
	return d.ownerPackage(repo, "container", strings.ToLower(repo.Name), tag)
}

// HasNPM checks the exact owner-scoped fixture version.
func (d *ForgejoDriver) HasNPM(ctx context.Context, repo Repo) (bool, error) {
	return d.NPMPackage(repo).Present(ctx)
}

// Present rejects a mismatched registry response.
func (p OwnerPackage) Present(ctx context.Context) (bool, error) {
	var pkg registryPackage
	err := labGetJSON(ctx, p.driver.client, p.endpoint, &pkg)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pkg.Name != p.name || pkg.Version != p.version {
		return false, ErrVerification
	}

	return true, nil
}

// Remove deletes only the fixture version that outlives its Forgejo repo.
func (p OwnerPackage) Remove(ctx context.Context) error {
	found, err := p.Present(ctx)
	if err != nil || !found {
		return err
	}
	if err = labSendJSON(ctx, p.driver.client, http.MethodDelete, p.endpoint, nil); err != nil {
		return err
	}
	found, err = p.Present(ctx)
	if found {
		return fmt.Errorf("package %s survived cleanup: %w", p.name, ErrVerification)
	}

	return err
}

// HasNPM checks GitLab's project package listing independently of npm.
func (d *GitLabDriver) HasNPM(ctx context.Context, repo Repo) (bool, error) {
	return d.hasPackage(ctx, repo, "npm", NPMName(d.Name(), repo), "0.1.0")
}

func (d *GitLabDriver) hasPackage(ctx context.Context, repo Repo, kind, name, version string) (bool, error) {
	var packages []registryPackage
	endpoint := fmt.Sprintf("%s/projects/%d/packages?package_type=%s&package_name=%s", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, kind, url.QueryEscape(name))
	if err := labGetJSON(ctx, d.client, endpoint, &packages); err != nil {
		return false, err
	}
	if packages == nil {
		return false, ErrVerification
	}
	for _, pkg := range packages {
		if pkg.Name == name && pkg.Version == version {
			return true, nil
		}
	}

	return false, nil
}

// ExportedMaven identifies a fixture in the provider's Maven namespace.
type ExportedMaven struct {
	Repo                     Repo
	Group, Artifact, Version string
}

// OwnerVersion is the exact version to delete before Forgejo repo cleanup.
func (p ExportedMaven) OwnerVersion(d *ForgejoDriver) OwnerPackage {
	return d.ownerPackage(p.Repo, "maven", p.Group+":"+p.Artifact, p.Version)
}

// Present checks the provider's own package listing, independently of Maven.
func (p ExportedMaven) Present(ctx context.Context, d ForgeDriver) (bool, error) {
	switch driver := d.(type) {
	case *ForgejoDriver:
		return p.OwnerVersion(driver).Present(ctx)
	case *GitLabDriver:
		return driver.hasPackage(ctx, p.Repo, "maven", strings.ReplaceAll(p.Group, ".", "/")+"/"+p.Artifact, p.Version)
	default:
		return false, ErrUnsupported
	}
}

// Read reads a single file of this publication through the contract client.
func (p ExportedMaven) Read(ctx context.Context, d ForgeDriver, file string) ([]byte, error) {
	var client labHTTP
	var base string
	switch driver := d.(type) {
	case *ForgejoDriver:
		client = driver.client
		base = strings.TrimRight(driver.endpoint.WebBaseURL, "/") + "/api/packages/" + url.PathEscape(p.Repo.Owner) + "/maven/"
	case *GitLabDriver:
		client = driver.client
		base = fmt.Sprintf("%s/projects/%d/packages/maven/", strings.TrimRight(driver.endpoint.APIBaseURL, "/"), p.Repo.ID)
	default:
		return nil, ErrUnsupported
	}
	path := strings.ReplaceAll(p.Group, ".", "/") + "/" + p.Artifact + "/" + p.Version + "/" + file
	if !fs.ValidPath(path) || strings.ContainsAny(path, `\\%?#`) || strings.Contains(file, "/") {
		return nil, ErrMissingInput
	}
	body, err := labGetBytes(ctx, client, base+path, (1<<20)+1)
	if len(body) > 1<<20 {
		return nil, ErrVerification
	}

	return body, err
}
