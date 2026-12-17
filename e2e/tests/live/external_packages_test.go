// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func packageKinds(mode live.FileReleaseMode) []string {
	if mode == live.NPMPackages {
		return []string{"npm"}
	}

	return []string{"debian", "rpm", "alpine"}
}

func packageVersion(mode live.FileReleaseMode, version, tag string) bool {
	want := strings.TrimPrefix(tag, "v")

	return version == want || mode == live.DistroPackages && strings.HasPrefix(version, want+"-") &&
		len(version) > len(want)+1 && !strings.ContainsAny(version, `/\%?#`)
}

type externalInventory struct {
	before, after live.PackageInventory
	tag           string
}

func checkGitLabNPM(t *testing.T, gl *live.GitLabDriver, repo live.Repo, names []string, want bool) {
	t.Helper()
	for _, name := range names {
		found, err := gl.HasConsumerNPM(workContext(t), repo, name, strings.TrimPrefix(releaseTag, "v"))
		if err != nil || found != want {
			t.Fatalf("GitLab npm %s at %s: present=%t, want %t: %v", name, releaseTag, found, want, err)
		}
	}
}

func packageForgejoDriver(t *testing.T, d live.ForgeDriver) *live.ForgejoDriver {
	t.Helper()
	driver, ok := d.(*live.ForgejoDriver)
	if !ok {
		t.Fatalf("expected Forgejo package driver, got %T", d)
	}

	return driver
}

// The Forgejo registry belongs to the exclusive lab account, not the
// repository. Never remove a pre-existing version to make the trial pass.
func beforeExternalPackages(t *testing.T, d live.ForgeDriver, repo live.Repo, names []string, mode live.FileReleaseMode) *externalInventory {
	t.Helper()
	if len(names) == 0 {
		return nil
	}
	ctx := workContext(t)
	if gl, ok := d.(*live.GitLabDriver); ok {
		checkGitLabNPM(t, gl, repo, names, false)

		return nil
	}
	fj := packageForgejoDriver(t, d)
	before, err := fj.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kinds := packageKinds(mode)
	for _, row := range before {
		// Linking a new version can relink every version of the same name.
		if slices.Contains(kinds, row.Type) && slices.Contains(names, row.Name) {
			t.Fatalf("refusing existing %s package %s@%s", row.Type, row.Name, row.Version)
		}
	}
	inventory := &externalInventory{before: before, tag: releaseTag}
	scope := fmt.Sprintf("%s %s release=%s", strings.Join(kinds, ","), strings.Join(names, ","), releaseTag)
	repo.CleanupPackages(t, scope, func(clean context.Context) error {
		// A failed release can publish after the last assertion. Re-list after
		// settlement, but never substitute a replacement for a witnessed ID.
		after, err := fj.OwnerInventory(clean)
		if err != nil {
			return err
		}
		for id, row := range inventory.after {
			if after[id] != row {
				return live.ErrVerification
			}
		}
		for id, row := range after {
			if _, existed := before[id]; existed || !slices.Contains(kinds, row.Type) || !slices.Contains(names, row.Name) ||
				(!packageVersion(mode, row.Version, releaseTag) && !packageVersion(mode, row.Version, inventory.tag)) ||
				row.Repository.ID != 0 && row.Repository.ID != repo.ID {
				continue
			}
			if err := fj.RemoveConsumerPackage(clean, repo, after, id); err != nil {
				return err
			}
		}

		return nil
	})

	return inventory
}

func checkExternalPackages(t *testing.T, d live.ForgeDriver, repo live.Repo, names []string, mode live.FileReleaseMode, inventory *externalInventory) {
	t.Helper()
	if len(names) == 0 {
		return
	}
	ctx := workContext(t)
	if gl, ok := d.(*live.GitLabDriver); ok {
		checkGitLabNPM(t, gl, repo, names, true)

		return
	}
	after, err := packageForgejoDriver(t, d).OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inventory.after = after
	if err = inventory.verify(repo, names, mode); err != nil {
		t.Fatal(err)
	}
}

func (inventory externalInventory) verify(repo live.Repo, names []string, mode live.FileReleaseMode) error {
	for id, row := range inventory.before {
		if inventory.after[id] != row {
			return fmt.Errorf("release changed existing owner package %d: %w", id, live.ErrVerification)
		}
	}
	want := map[string]bool{}
	kinds := packageKinds(mode)
	for _, kind := range kinds {
		for _, name := range names {
			want[kind+"/"+name] = true
		}
	}
	for id, row := range inventory.after {
		if _, existed := inventory.before[id]; existed {
			continue
		}
		if !slices.Contains(kinds, row.Type) || !slices.Contains(names, row.Name) || !packageVersion(mode, row.Version, inventory.tag) ||
			mode == live.NPMPackages && !want[row.Type+"/"+row.Name] ||
			row.Repository.ID != 0 && row.Repository.ID != repo.ID {
			return fmt.Errorf("unexpected owner package %s %s@%s: %w", row.Type, row.Name, row.Version, live.ErrVerification)
		}
		delete(want, row.Type+"/"+row.Name)
	}
	if len(want) != 0 {
		return fmt.Errorf("missing %s registry publications: %v: %w", inventory.tag, want, live.ErrVerification)
	}

	return nil
}

// Pin the external release and its MR route together before provisioning.
// Distro signing applies to release assets, not a GitLab package registry.
func (review *externalReview) setup(gl *live.GitLabDriver, layer live.PublishedLayer, allowed, kind string, mode live.FileReleaseMode) releaseSetup {
	return func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
		t.Helper()
		pub := readFixtureBytes(t, requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE"))
		publication := auxRepo(ctx, t, gl, "publication")
		repo.PublicationProject, repo.PublicationID = publication.Owner+"/"+publication.Name, publication.ID
		in := releaseInputs{
			releaseOptions: releaseOptions{external: true}, layer: layer, kind: kind,
			image: pinnedImage(t, strings.ToUpper(kind)+"_IMAGE"), signer: pinnedImage(t, "SIGNER_IMAGE"),
			keyHash: fmt.Sprintf("%x", sha256.Sum256(pub)), registry: registryHost(t, gl),
			buildTags: live.BuildTags(gl.Endpoint(), kind), publication: repo.PublicationProject,
		}
		if mode != live.DistroPackages && os.Getenv("FORGE_CI_E2E_RELEASE_JOB_IMAGE") != "" {
			in.jobImage = pinnedImage(t, "RELEASE_JOB_IMAGE")
		}
		body := in.gitlab(*repo, allowed)
		if mode == live.DistroPackages {
			const disabled = "sign-distro-packages: false"
			if strings.Count(body, disabled) != 1 {
				t.Fatal("expected one distro signing input")
			}
			body = strings.Replace(body, disabled, "sign-distro-packages: true", 1)
		} else {
			body += in.rendererInput(ctx, t, gl)
		}
		if review.consumer.Policy != "" {
			body = review.withMRGate(ctx, t, gl, body)
		}
		policy := auxRepo(ctx, t, gl, "policy")
		sha, err := gl.PushTree(ctx, policy, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{"policy.yml": body}})
		if err != nil {
			t.Fatal(err)
		}
		if err = gl.PinReleasePolicy(ctx, *repo, policy, sha); err != nil {
			t.Fatal(err)
		}
		t.Logf("release policy=%s/%s@%s", policy.Owner, policy.Name, sha)
		review.policy, review.sha = policy, sha
		provisionRelease(ctx, t, d, *repo, in.provisionKind())
	}
}

func requireDistroKey(t *testing.T) string {
	t.Helper()
	keyring := requiredEnv(t, "GPG_PUBLIC_KEYRING")
	if info, err := os.Stat(keyring); !filepath.IsAbs(keyring) || err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatal("expected an absolute path to the release bot's exported public keyring")
	}
	if _, err := exec.LookPath("gpgv"); err != nil {
		t.Fatal(err)
	}

	return keyring
}

// A GPG-signed package has a detached signature instead of a Cosign
// bundle. Its bytes have already passed the signed sums and provenance.
// Return the exact remainder for the usual Cosign inventory check.
func verifyDistroFiles(t *testing.T, release live.Release, dir string, registry bool) live.Release {
	t.Helper()
	keyring := requireDistroKey(t)
	home := t.TempDir()
	assets := map[string]live.ReleaseAsset{}
	for _, asset := range release.Assets {
		assets[asset.Name] = asset
	}
	var formats []string
	for name := range assets {
		ext := filepath.Ext(name)
		if ext != ".rpm" && ext != ".deb" && ext != ".apk" {
			continue
		}
		signature, ok := assets[name+".sig"]
		if !ok {
			t.Fatalf("missing signature for %s", name)
		}
		path, err := live.DownloadReleaseAsset(workContext(t), suite.session.HTTP(), signature, dir)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(workContext(t), "gpgv", "--homedir", home, "--keyring", keyring, path, filepath.Join(dir, name))
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		if err = cmd.Run(); err != nil {
			t.Fatalf("verify OpenPGP signature of %s: %v", name, err)
		}
		formats = append(formats, ext)
		delete(assets, name)
		delete(assets, signature.Name)
	}
	if len(formats) == 0 || registry && (!slices.Contains(formats, ".deb") || !slices.Contains(formats, ".rpm") || !slices.Contains(formats, ".apk")) {
		t.Fatalf("incomplete signed distro packages: %v", formats)
	}
	release.Assets = slices.DeleteFunc(slices.Clone(release.Assets), func(a live.ReleaseAsset) bool {
		_, keep := assets[a.Name]

		return !keep
	})

	return release
}
