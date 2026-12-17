// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

type releaseTrial struct {
	driver      live.ForgeDriver
	repo        live.Repo
	binary, dir string
}

func (trial releaseTrial) run(t *testing.T, refusal string, args ...string) string {
	t.Helper()
	ep := endpointOf(t, trial.driver)
	args = append(args, "--server-url", ep.WebBaseURL, "--repository", trial.repo.Owner+"/"+trial.repo.Name)
	cmd := exec.CommandContext(workContext(t), trial.binary, args...)
	cmd.Dir = trial.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SSL_CERT_FILE=" + suite.session.CAFile(), "FORGE_CI_PROVIDER=" + trial.driver.Name(),
		strings.ToUpper(trial.driver.Name()) + "_TOKEN=" + ep.Credential.Token}
	out, err := cmd.CombinedOutput()
	if refusal != "" {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), refusal) {
			t.Fatalf("%s: expected validation failure %q, got %v", args[1], refusal, err)
		}
	} else if err != nil {
		t.Fatalf("%s: %v", args[1], err)
	}

	return string(out)
}

func (trial releaseTrial) check(t *testing.T, tag string, want map[string][32]byte) live.Release {
	t.Helper()
	rel, err := trial.driver.FetchRelease(workContext(t), trial.repo, tag)
	if err != nil || rel.TagName != tag || len(rel.Assets) != len(want) {
		t.Fatalf("unexpected release %s (%d assets): %v", tag, len(rel.Assets), err)
	}
	left := maps.Clone(want)
	dir := t.TempDir()
	for _, asset := range rel.Assets {
		sum, ok := left[asset.Name]
		if !ok {
			t.Fatalf("%s: duplicate or unexpected asset %s", tag, asset.Name)
		}
		delete(left, asset.Name)
		path, err := live.DownloadReleaseAsset(workContext(t), suite.session.HTTP(), asset, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = live.VerifyFileSHA256(path, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}

	return rel
}

func TestRelease_Policy_IsWhatTheForgeRecords(t *testing.T) {
	_, drivers := openLabDrivers(t)
	binary := buildLabCLI(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			trial := releaseTrial{d, live.NewScratchRepo(workContext(t), t, d, "prerelease", live.RepoOpts{}), binary, t.TempDir()}
			trial.checkPrerelease(t)
		})
	}
}

func (trial releaseTrial) checkPrerelease(t *testing.T) {
	t.Helper()
	const tag = "v0.0.6-rc.1"
	const asset = "policy.txt"
	const payload = "policy\n"
	for file, body := range map[string]string{"notes.md": "prerelease policy\n", asset: payload} {
		if err := os.WriteFile(filepath.Join(trial.dir, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	head, err := trial.driver.PushTree(workContext(t), trial.repo, trial.dir, live.Trigger{Kind: live.TriggerTag, Tag: tag})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("consumer=%s/%s commit=%s tag=%s", trial.repo.Owner, trial.repo.Name, head, tag)
	args := make([]string, 0, 12)
	args = append(args, "release", "publish", "--strategy", "reconcile", "--tag", tag, "--release-notes-file", "notes.md", "--asset", asset)
	trial.run(t, "under release-policy stable", args...)
	if _, err = trial.driver.FetchRelease(workContext(t), trial.repo, tag); !errors.Is(err, live.ErrReleaseNotFound) {
		t.Fatalf("cannot confirm absence after policy refusal: %v", err)
	}
	args = append(args, "--release-policy=stable-prerelease")
	if trial.driver.Name() == "forgejo" {
		trial.run(t, "", args...)
		draft, readErr := trial.driver.FetchRelease(workContext(t), trial.repo, tag)
		if readErr != nil || draft.TagName != tag {
			t.Fatalf("read prerelease draft: %v", readErr)
		}
		requirePrerelease(t, trial.driver.Name(), draft, true)
	}
	args = append(args, "--draft=false")
	want := map[string][32]byte{asset: sha256.Sum256([]byte(payload))}
	for range 2 {
		trial.run(t, "", args...)
		requirePrerelease(t, trial.driver.Name(), trial.check(t, tag, want), false)
	}
	if err = os.WriteFile(filepath.Join(trial.dir, asset), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	trial.run(t, "policy.txt differs; refusing to replace it", args...)
	requirePrerelease(t, trial.driver.Name(), trial.check(t, tag, want), false)
}

func requirePrerelease(t *testing.T, forge string, rel live.Release, draft bool) {
	t.Helper()
	if forge == "gitlab" {
		if !strings.Contains(rel.Body, "**Pre-release.**") {
			t.Fatal("missing GitLab prerelease marker")
		}

		return
	}
	if rel.Draft == nil || *rel.Draft != draft || rel.Prerelease == nil || !*rel.Prerelease {
		t.Fatalf("expected native prerelease with draft=%t", draft)
	}
}

const retentionNotes = "retention fixture"

func (trial releaseTrial) checkRetention(t *testing.T, tag string, files map[string][32]byte) {
	t.Helper()
	got := trial.check(t, tag, files)
	// GitLab records prerelease status in the description, not native flags.
	if got.Name != "retention "+tag || got.Body != retentionNotes {
		t.Fatalf("%s: unexpected release title %q or body %q", tag, got.Name, got.Body)
	}
	if trial.driver.Name() == "forgejo" {
		requireStableForgejoRelease(t, got)
	}
}

func requireStableForgejoRelease(t *testing.T, rel live.Release) {
	t.Helper()
	if rel.Draft == nil || *rel.Draft || rel.Prerelease == nil || *rel.Prerelease {
		t.Fatalf("%s: expected a published stable release", rel.TagName)
	}
}

func (trial releaseTrial) publish(t *testing.T, tag string, large bool) map[string][32]byte {
	t.Helper()
	files := []string{
		"app.tar.gz", "checksums.txt", "checksums.txt.sigstore.json",
		"checksums.sha256", "checksums.sha256.sigstore.json",
		"app-0.0.1-sboms.tar.gz", "app-0.0.1-sboms.tar.gz.sigstore.json",
		"app.tar.gz.sbom.json", "app.tar.gz.cdx.sbom.json", "app.cdx.json",
		"slsa-provenance.intoto.json", "slsa-provenance.intoto.json.sigstore.json",
	}
	want := map[string][32]byte{}
	name := "retention " + tag
	args := make([]string, 0, 11+2*len(files))
	args = append(args, "release", "publish", "--strategy", "reconcile", "--tag", tag, "--draft=false", "--release-name", name, "--release-notes-file", "notes.md")
	for _, file := range files {
		body := []byte(tag + " fixture " + file + "\n")
		if large && file == "app.tar.gz" {
			body = append(body, make([]byte, (40<<20)-len(body))...)
			body[len(body)-1] = 0xff
		}
		if err := os.WriteFile(filepath.Join(trial.dir, file), body, 0o600); err != nil {
			t.Fatal(err)
		}
		want[file] = sha256.Sum256(body)
		args = append(args, "--asset", file)
	}
	trial.run(t, "", args...)
	trial.checkRetention(t, tag, want)
	if !large {
		trial.run(t, "", args...)
		trial.run(t, "different asset set", args[:len(args)-2]...)
		trial.checkRetention(t, tag, want)

		file := filepath.Join(trial.dir, "app.tar.gz")
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the count and bytes identical so only the name can cause refusal.
		const replacement = "replacement.tar.gz"
		if err = os.WriteFile(filepath.Join(trial.dir, replacement), body, 0o600); err != nil {
			t.Fatal(err)
		}
		renamed := slices.Clone(args)
		renamed[slices.Index(args, "app.tar.gz")] = replacement
		trial.run(t, "published asset "+replacement+" is missing", renamed...)
		trial.checkRetention(t, tag, want)

		body[0] ^= 1
		if err = os.WriteFile(file, body, 0o600); err != nil {
			t.Fatal(err)
		}
		trial.run(t, "app.tar.gz differs; refusing to replace it", args...)
		trial.checkRetention(t, tag, want)
	}

	return want
}

func TestRelease_AssetRetentionPreservesEvidence(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			const old, newest = "v0.0.1", "v0.0.2"
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte(retentionNotes), 0o600); err != nil {
				t.Fatal(err)
			}
			trial := releaseTrial{d, live.NewScratchRepo(workContext(t), t, d, "retention", live.RepoOpts{}), buildLabCLI(t), dir}
			_, err := d.PushTree(workContext(t), trial.repo, dir, live.Trigger{Kind: live.TriggerTag, Tag: newest, AdditionalTags: []string{old}})
			if err != nil {
				t.Fatal(err)
			}
			older := trial.publish(t, old, false)
			// Some forge timestamps resolve only to whole seconds.
			select {
			case <-time.After(time.Second):
			case <-workContext(t).Done():
				t.Fatal(workContext(t).Err())
			}
			latest := trial.publish(t, newest, true)
			args := []string{"release", "asset-retention", "--keep", "1", "--max-delete", "1"}
			if !strings.Contains(trial.run(t, "", args...), "would delete") {
				t.Fatal("preview did not plan a deletion")
			}
			trial.checkRetention(t, old, older)
			trial.checkRetention(t, newest, latest)
			if !strings.Contains(trial.run(t, "", slices.Concat(args, []string{"--dry-run=false"})...), "deleted 1 files") {
				t.Fatal("expected exactly one deletion")
			}
			delete(older, "app.tar.gz")
			trial.checkRetention(t, old, older)
			trial.checkRetention(t, newest, latest)
		})
	}
}
