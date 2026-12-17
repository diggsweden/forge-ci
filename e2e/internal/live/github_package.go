// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-github/v91/github"
)

const (
	githubRegistry    = "ghcr.io"
	githubContainer   = "container"
	githubPublic      = "public"
	cosignSignature   = ".sig"
	cosignAttestation = ".att"
)

// ScratchPackage owns only the container named after a newly created
// scratch repository. The controller's package credential never enters Actions.
type ScratchPackage struct {
	api            *github.Client
	repo           Repo
	actor, token   string
	id             int64
	deleting       bool
	restoreAllowed bool
}

func packageToken(path string) (string, error) {
	info, err := os.Lstat(path)
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "", ErrMissingInput
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	data, readErr := readPackageToken(file, info)
	defer clear(data)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", ErrMissingInput
	}

	return token, nil
}

func readPackageToken(f *os.File, info os.FileInfo) ([]byte, error) {
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0o077 != 0 {
		return nil, ErrVerification
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return data, ErrMissingInput
	}

	return data, nil
}

func (d *GitHubDriver) packageClient(ctx context.Context, t *testing.T, path string) (*ScratchPackage, map[string]bool) {
	t.Helper()
	token, err := packageToken(path)
	if err != nil || token == d.doc.Token {
		t.Fatal("expected a separate private package credential file")
	}
	api, err := github.NewClient(github.WithHTTPClient(&http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}), github.WithAuthToken(token))
	if err != nil {
		t.Fatal("cannot initialize package controller")
	}
	user, resp, err := api.Users.Get(ctx, "")
	if err != nil || user.GetID() != d.doc.Actor.ID || user.GetLogin() == "" {
		t.Fatal("package controller must match the admitted session actor")
	}
	scopes := map[string]bool{}
	for raw := range strings.SplitSeq(resp.Header.Get("X-OAuth-Scopes"), ",") {
		scopes[strings.TrimSpace(raw)] = true
	}

	return &ScratchPackage{api: api, actor: user.GetLogin(), token: token}, scopes
}

// CheckPublicPackage binds a retained package to the approved producer and
// version before handing its digest to a new consumer. Never adopt it for cleanup.
func (d *GitHubDriver) CheckPublicPackage(ctx context.Context, t *testing.T, path string, repo Repo, ref name.Digest, packageID, versionID int64) {
	t.Helper()
	pkg, ok := d.publicPackageName(repo, ref)
	if !ok || packageID <= 0 || versionID <= 0 {
		t.Fatal("expected an approved source package and positive producer, package and version IDs")
	}
	reader := d.packageReader(ctx, t, path)
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", false); err != nil {
		t.Fatal(err)
	}
	item, _, err := reader.api.Organizations.GetPackage(ctx, repo.Owner, githubContainer, pkg)
	if err != nil || item.GetID() != packageID || !matchesGitHubPackage(item, repo, pkg, githubPublic) {
		t.Fatal("source package is not public or its producer binding changed")
	}
	version, _, err := reader.api.Organizations.PackageGetVersion(ctx, repo.Owner, githubContainer, pkg, versionID)
	if err != nil || !matchesPackageVersion(version, versionID, ref.DigestStr()) {
		t.Fatal("source package version differs from the acknowledged digest")
	}
}

func matchesPackageVersion(version *github.PackageVersion, id int64, digest string) bool {
	return version.GetID() == id && version.GetName() == digest && version.DeletedAt == nil
}

func (d *GitHubDriver) publicPackageName(repo Repo, ref name.Digest) (string, bool) {
	pkg, ok := strings.CutPrefix(ref.RepositoryStr(), repo.Owner+"/")

	return pkg, ok && d.approvedGitHubOwner(repo) && repo.ID > 0 && ref.RegistryStr() == githubRegistry &&
		strings.HasPrefix(repo.Name, "fci-") && strings.HasPrefix(pkg, repo.Name+"/")
}

func matchesGitHubPackage(item *github.Package, repo Repo, pkg, visibility string) bool {
	return item.GetName() == pkg && item.GetPackageType() == githubContainer &&
		item.GetVisibility() == visibility && item.GetOwner().GetID() == githubTrialOrgID &&
		item.GetRepository().GetID() == repo.ID && item.GetRepository().GetFullName() == repo.Owner+"/"+repo.Name
}

func (d *GitHubDriver) packageReader(ctx context.Context, t *testing.T, path string) *ScratchPackage {
	t.Helper()
	reader, scopes := d.packageClient(ctx, t, path)
	if !scopes["read:packages"] && !scopes["write:packages"] {
		t.Fatal("package readback requires read:packages or write:packages")
	}

	return reader
}

// GuardPrivatePackage requires a vacant scratch package on a private scratch
// repository (so GitHub Container Registry inherits private visibility).
func (d *GitHubDriver) GuardPrivatePackage(ctx context.Context, t *testing.T, repo Repo, path string, restore bool) *ScratchPackage {
	t.Helper()

	return d.guardPackage(ctx, t, repo, path, restore, true)
}

// GuardMavenPackage isolates read-only registry access from package cleanup.
func (d *GitHubDriver) GuardMavenPackage(ctx context.Context, t *testing.T, repo Repo, path, readerPath string, private bool) *ScratchPackage {
	t.Helper()
	reader := d.packageReader(ctx, t, readerPath)
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	cmd := exec.CommandContext(ctx, "cosign", "login", githubRegistry)
	cmd.Args = append(cmd.Args, "--username", reader.actor, "--password-stdin")
	cmd.Stdin = strings.NewReader(reader.token)
	if err := cmd.Run(); err != nil {
		t.Fatalf("GHCR reader login: %v", err)
	}

	pkg := d.guardPackage(ctx, t, repo, path, false, private)
	// Keep the controller API for package management only. All registry
	// reads, including tag resolution and Cosign, use the admitted reader.
	pkg.actor, pkg.token = reader.actor, reader.token

	return pkg
}

func (d *GitHubDriver) packageScratch(t *testing.T, repo Repo) *githubScratch {
	t.Helper()
	scratch, ok := repo.Handle.(*githubScratch)
	if !ok || scratch == nil || scratch.repoID != repo.ID || scratch.actions != d.client.API().Actions ||
		scratch.pkg != nil || !d.approvedGitHubOwner(repo) ||
		!regexp.MustCompile(`^fci-(parent|recovery|maven)-[0-9a-f]{8}$`).MatchString(repo.Name) {
		t.Fatal("expected a disposable package fixture in the approved organization")
	}

	return scratch
}

func (d *GitHubDriver) guardPackage(ctx context.Context, t *testing.T, repo Repo, path string, restore, private bool) *ScratchPackage {
	t.Helper()
	scratch := d.packageScratch(t, repo)
	bind := d.client.ReadArtifacts
	if private {
		bind = d.client.ReadPrivateArtifacts
	}
	if _, err := bind(ctx, repo.Name, repo.ID); err != nil {
		t.Fatal(err)
	}
	pkg, scopes := d.packageClient(ctx, t, path)
	if !validCleanupScopes(scopes, restore) {
		t.Fatal("expected package-only read and delete scopes, plus write for restoration")
	}
	pkg.repo, pkg.restoreAllowed = repo, restore
	if found, err := pkg.lookup(ctx); err != nil || found {
		t.Fatal("package name is not confirmed absent; refusing publication")
	}
	scratch.pkg = pkg

	return pkg
}

func validCleanupScopes(scopes map[string]bool, restore bool) bool {
	if !scopes["delete:packages"] {
		return false
	}
	if restore {
		return scopes["write:packages"]
	}

	return scopes["read:packages"] || scopes["write:packages"]
}

// Manifest reads a tag from the confirmed scratch package.
func (p *ScratchPackage) Manifest(ctx context.Context, tag string) ([]byte, error) {
	ref, err := name.NewTag(githubRegistry+"/"+p.repo.Owner+"/"+p.repo.Name+":"+tag, name.StrictValidation)
	if err != nil || !p.matchesRegistryRepo(ref.Context()) {
		return nil, ErrMissingInput
	}
	desc, err := remote.Get(ref, remote.WithContext(ctx), p.registryAuth())
	if err != nil {
		return nil, ErrVerification
	}

	return desc.Manifest, nil
}

// Index reads only a digest in the confirmed scratch package.
func (p *ScratchPackage) Index(ctx context.Context, ref name.Digest) (v1.ImageIndex, error) {
	if !p.matchesRegistryRepo(ref.Context()) {
		return nil, ErrMissingInput
	}

	return remote.Index(ref, remote.WithContext(ctx), p.registryAuth())
}

// Evidence returns the exact OCI referrer and legacy Cosign tag inventory.
// The pinned workflow separately verifies the signatures and predicates.
func (p *ScratchPackage) Evidence(ctx context.Context, digest string) ([]string, error) {
	ref, err := name.NewDigest(githubRegistry+"/"+p.repo.Owner+"/"+p.repo.Name+"@"+digest, name.StrictValidation)
	if err != nil || !p.matchesRegistryRepo(ref.Context()) {
		return nil, ErrMissingInput
	}
	opts := []remote.Option{remote.WithContext(ctx), p.registryAuth()}
	idx, err := remote.Referrers(ref, opts...)
	if err != nil {
		return nil, ErrVerification
	}
	manifest, err := idx.IndexManifest()
	if err != nil {
		return nil, ErrVerification
	}
	var identities []string
	for _, entry := range manifest.Manifests {
		identities = append(identities, entry.Digest.String())
	}
	for _, suffix := range []string{cosignSignature, cosignAttestation} {
		tag := ref.Context().Tag(strings.ReplaceAll(digest, ":", "-") + suffix)
		desc, err := remote.Head(tag, opts...)
		if registryNotFound(err) {
			continue
		}
		if err != nil {
			return nil, ErrVerification
		}
		identities = append(identities, suffix+":"+desc.Digest.String())
	}
	if len(identities) == 0 {
		return nil, ErrVerification
	}
	slices.Sort(identities)

	return identities, nil
}

// Confirm waits for the private package and returns its verified ID.
func (p *ScratchPackage) Confirm(ctx context.Context) (int64, error) {
	if err := p.wait(ctx, true); err != nil {
		return 0, err
	}

	return p.id, nil
}

// Restore only a package this trial just deleted, never an old tombstone.
func (p *ScratchPackage) Restore(ctx context.Context) error {
	if p.id == 0 || !p.restoreAllowed {
		return ErrMissingInput
	}
	p.restoreAllowed = false
	if err := p.remove(ctx); err != nil {
		return err
	}
	p.deleting = false
	resp, err := p.api.Organizations.RestorePackage(ctx, p.repo.Owner, githubContainer, p.repo.Name)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("package restoration not acknowledged: %w", ErrVerification)
	}

	return p.wait(ctx, true)
}

func (p *ScratchPackage) remove(ctx context.Context) error {
	if found, err := p.lookup(ctx); err != nil || !found || p.deleting {
		return ErrVerification
	}
	p.deleting = true
	resp, err := p.api.Organizations.DeletePackage(ctx, p.repo.Owner, githubContainer, p.repo.Name)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("package deletion not acknowledged: %w", ErrVerification)
	}

	return p.wait(ctx, false)
}

func (p *ScratchPackage) cleanup(ctx context.Context) error {
	found, err := p.lookup(ctx)
	if err != nil || !found {
		return err
	}
	if p.deleting {
		return fmt.Errorf("unconfirmed deletion; no retry: %w", ErrVerification)
	}

	return p.remove(ctx)
}

func (p *ScratchPackage) lookup(ctx context.Context) (bool, error) {
	item, resp, err := p.api.Organizations.GetPackage(ctx, p.repo.Owner, githubContainer, p.repo.Name)
	if githubAbsent(resp, err) {
		return false, nil
	}
	if err != nil || item.GetID() <= 0 || p.id != 0 && p.id != item.GetID() ||
		!matchesGitHubPackage(item, p.repo, p.repo.Name, "private") {
		return false, ErrVerification
	}
	p.id = item.GetID()

	return true, nil
}

func (p *ScratchPackage) wait(ctx context.Context, present bool) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	return observeLab(ctx, func() (bool, error) {
		found, err := p.lookup(ctx)

		return found == present, err
	})
}

func (p *ScratchPackage) registryAuth() remote.Option {
	return remote.WithAuth(&authn.Basic{Username: p.actor, Password: p.token})
}

func (p *ScratchPackage) matchesRegistryRepo(ref name.Repository) bool {
	return ref.RegistryStr() == githubRegistry && ref.RepositoryStr() == p.repo.Owner+"/"+p.repo.Name && p.id != 0
}

func registryNotFound(err error) bool {
	var status *transport.Error

	return errors.As(err, &status) && status.StatusCode == http.StatusNotFound
}
