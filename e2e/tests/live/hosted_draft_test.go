// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

func TestGitHubRelease_SignedDraftRecovery(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		driver := openGitHubDriver(t)
		binary := buildLabCLI(t)
		keys := ephemeralSigningDir(t)
		for _, visibility := range []string{"public", "private"} {
			t.Run(liveCase(t, visibility), func(t *testing.T) {
				recoverDraft(t, driver, binary, keys, visibility == "private")
			})
		}
	})
}

const draftTag = "v1.0.0"

// Only the job token can write the checkpoint. Signing stays on the host.
const interruptedDraftWorkflow = `name: Draft checkpoint
on:
  push:
    tags: ['v1.0.0']
permissions: {}
jobs:
  prepare:
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - run: |
          test "$GITHUB_RUN_ATTEMPT" = 1
          printf 'source=%s\n' "$GITHUB_SHA" > payload.txt
      - uses: actions/upload-artifact@043fb46d1a93c77aae656e7c1c64a875d1fc6a0a
        with:
          name: delivery
          path: payload.txt
          if-no-files-found: error
          retention-days: 1
  draft:
    needs: prepare
    permissions:
      contents: write
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - uses: actions/download-artifact@3e5f45b2cfb9172054b4087a40e8e0b5a5461e7c
        with:
          name: delivery
      - run: printf 'source=%s\n' "$GITHUB_SHA" | cmp - payload.txt
      - name: Stage first asset
        if: github.run_attempt == '1'
        env:
          GH_TOKEN: ${{ github.token }}
        run: |
          gh release create "$GITHUB_REF_NAME" payload.txt --repo "$GITHUB_REPOSITORY" \
            --verify-tag --draft --title "checkpoint-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" --notes "Signed delivery"
      - name: Await cancellation
        if: github.run_attempt == '1'
        run: |
          sleep 180
          exit 1
      - name: Verify surviving draft
        if: github.run_attempt == '2'
        env:
          GH_TOKEN: ${{ github.token }}
        run: |
          asset=$(gh api "repos/$GITHUB_REPOSITORY/releases" --jq '.[0].assets[0].id')
          gh api -H 'Accept: application/octet-stream' "repos/$GITHUB_REPOSITORY/releases/assets/$asset" | cmp - payload.txt
`

func TestGitHubRelease_InterruptedDraft(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		driver := openGitHubDriver(t)
		binary, keys := buildLabCLI(t), ephemeralSigningDir(t)
		ctx, cancel := context.WithTimeout(workContext(t), 8*time.Minute)
		defer cancel()
		repo := live.NewScratchRepo(ctx, t, driver, "interrupt", live.RepoOpts{})
		trigger := live.Trigger{Kind: live.TriggerTag, Tag: draftTag, Workflow: "draft.yml",
			Overlays: map[string]string{".github/workflows/draft.yml": interruptedDraftWorkflow}}
		head, err := driver.PushTree(ctx, repo, t.TempDir(), trigger)
		if err != nil {
			t.Fatal(err)
		}
		trigger.HeadSHA = head
		tag, err := driver.GitHubReleaseTag(ctx, repo, draftTag, head)
		if err != nil {
			t.Fatal(err)
		}
		checkpoint, err := driver.InterruptGitHubDraft(ctx, repo, trigger)
		if err != nil {
			t.Fatal(err)
		}
		if checkpoint.TagObject != tag {
			t.Fatal("draft upload changed the annotated tag")
		}
		t.Logf("cancelled https://github.com/%s/%s/actions/runs/%d at %+v", repo.Owner, repo.Name, checkpoint.Run, checkpoint)
		retry, err := driver.RetryGitHubDraft(ctx, repo, trigger, checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("verified draft handoff: %+v", retry)
		run := live.RunResult{Repo: repo, ID: strconv.FormatInt(checkpoint.Run, 10), HeadSHA: head}
		draft := readStagedDraft(ctx, t, driver, repo, head, tag, &checkpoint)
		checkDraftArchive(ctx, t, driver, run, retry, draft.payload)
		dir := t.TempDir()
		files := signDelivery(t, binary, dir, keys, head)
		draft.publish(ctx, t, driver, false, binary, dir, keys, files)
		if err = driver.VerifyDraftHistory(ctx, repo, trigger, checkpoint.Run); err != nil {
			t.Fatal(err)
		}
	})
}

func checkDraftArchive(ctx context.Context, t *testing.T, driver *live.GitHubDriver, run live.RunResult, retry live.DraftHandoff, payload []byte) {
	t.Helper()
	item, err := driver.GitHubRunArtifact(ctx, run, "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if item.GetID() != retry.Artifact || item.GetDigest() != retry.Digest {
		t.Fatal("delivery archive changed after retry")
	}
	archive, err := driver.GitHubArtifact(ctx, run, item)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesDraftArchive(archive, payload, run.HeadSHA) {
		t.Fatal("original archive, surviving draft payload and tagged commit disagree")
	}
}

func matchesDraftArchive(archive, payload []byte, head string) bool {
	files, err := live.ReadArtifactZip(archive, "", map[string]int64{"payload.txt": 1024}, 1024)

	return err == nil && bytes.Equal(files["payload.txt"], payload) && string(payload) == "source="+head+"\n"
}

func draftArgs() []string {
	return []string{"--tag", draftTag, "--release-notes-file", "notes.md"}
}

func recoverDraft(t *testing.T, driver *live.GitHubDriver, binary, keys string, private bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 5*time.Minute)
	defer cancel()
	repo := live.NewScratchRepo(ctx, t, driver, "draft", live.RepoOpts{Private: private})
	head, err := driver.PushTree(ctx, repo, t.TempDir(), live.Trigger{
		Kind: live.TriggerTag, Tag: draftTag, Overlays: map[string]string{"fixture.txt": "signed delivery\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := driver.GitHubReleaseTag(ctx, repo, draftTag, head)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := signDelivery(t, binary, dir, keys, head)
	// Reproduce the persisted state after only the first asset was uploaded.
	partial := append(draftArgs(), "--draft=true", "--asset", "payload.txt")
	if err = driver.PublishGitHub(ctx, repo, private, binary, dir, "", partial...); err != nil {
		t.Fatalf("create incomplete draft: %v", err)
	}
	draft := readStagedDraft(ctx, t, driver, repo, head, tag, nil)
	draft.publish(ctx, t, driver, private, binary, dir, keys, files)
}

type stagedDraft struct {
	repo      live.Repo
	head, tag string
	id        int64
	payload   []byte
}

func readStagedDraft(ctx context.Context, t *testing.T, driver *live.GitHubDriver, repo live.Repo, head, tag string, checkpoint *live.DraftCheckpoint) stagedDraft {
	t.Helper()
	drafts, err := driver.GitHubReleases(ctx, repo, draftTag, head)
	if err != nil || len(drafts) != 1 {
		t.Fatalf("expected one draft: %v", err)
	}
	draft := drafts[0]
	if draft.GetID() <= 0 || !draft.GetDraft() || draft.GetPrerelease() || draft.PublishedAt != nil ||
		draft.GetTagName() != draftTag || strings.TrimSpace(draft.GetBody()) != "Signed delivery" || len(draft.Assets) != 1 ||
		draft.Assets[0].GetName() != "payload.txt" || draft.Assets[0].GetState() != "uploaded" {
		t.Fatal("expected an unpublished draft with only the payload")
	}
	payload, err := driver.GitHubAsset(ctx, repo, draft.Assets[0].GetID(), true)
	if err != nil || string(payload) != "source="+head+"\n" {
		t.Fatalf("draft payload does not match the tagged commit: %v", err)
	}
	current, err := driver.GitHubReleaseTag(ctx, repo, draftTag, head)
	if err != nil || current != tag {
		t.Fatalf("draft changed release refs: got %s, want %s: %v", current, tag, err)
	}
	if checkpoint != nil {
		if err = checkpoint.Verify(drafts, current); err != nil {
			t.Fatal(err)
		}
	} else if draft.GetName() != draftTag {
		t.Fatal("unexpected incomplete draft title")
	}

	return stagedDraft{repo: repo, head: head, tag: tag, id: draft.GetID(), payload: payload}
}

func (draft stagedDraft) publish(ctx context.Context, t *testing.T, driver *live.GitHubDriver, private bool, binary, dir, keys string, files []string) {
	t.Helper()
	repo, head, tag, payload := draft.repo, draft.head, draft.tag, draft.payload
	if !bytes.Equal(payload, readFixtureBytes(t, filepath.Join(dir, "payload.txt"))) {
		t.Fatal("signed payload differs from draft")
	}
	final := append(draftArgs(), "--draft=false")
	for _, file := range files {
		final = append(final, "--asset", file)
	}
	publish := func(refusal string) (int64, map[string]int64) {
		t.Helper()
		if publishErr := driver.PublishGitHub(ctx, repo, private, binary, dir, refusal, final...); publishErr != nil {
			t.Fatalf("publish signed delivery: %v", publishErr)
		}
		got, refErr := driver.GitHubReleaseTag(ctx, repo, draftTag, head)
		if refErr != nil || got != tag {
			t.Fatalf("publication changed release refs: %v", refErr)
		}
		releases, readErr := driver.GitHubReleases(ctx, repo, draftTag, head)
		if readErr != nil || len(releases) != 1 {
			t.Fatalf("expected one release and no residual draft: %v", readErr)
		}

		return releases[0].GetID(), signedAssetIDs(t, releases[0], files)
	}
	// Recovery may recreate the incomplete draft. Published IDs are immutable.
	id, assets := publish("")
	if retryID, retry := publish(""); retryID != id || !maps.Equal(retry, assets) {
		t.Fatal("identical retry replaced the signed release or its assets")
	}
	// Change one byte without changing the size. Matching names and sizes
	// must not allow a retry to replace the payload under its old signature.
	changed := bytes.Clone(payload)
	changed[0] ^= 1
	if err := os.WriteFile(filepath.Join(dir, "payload.txt"), changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if retryID, retry := publish(`asset "payload.txt" does not match requested size and digest`); retryID != id || !maps.Equal(retry, assets) {
		t.Fatal("refused retry replaced the signed release or its assets")
	}
	download := t.TempDir()
	for name, asset := range assets {
		want := payload
		if name != "payload.txt" {
			want = readFixtureBytes(t, filepath.Join(dir, name))
		}
		body, readErr := driver.GitHubAsset(ctx, repo, asset, private)
		if readErr != nil || !bytes.Equal(body, want) {
			t.Fatalf("changed or unreadable %s: %v", name, readErr)
		}
		if err := os.WriteFile(filepath.Join(download, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	verifyDelivery(ctx, t, download, keys)
	t.Logf("%s/%s id=%d head=%s tag=%s draft=%d release=%d assets=%v", repo.Owner, repo.Name, repo.ID, head, tag, draft.id, id, assets)
}

func signedPublication(r *github.RepositoryRelease) bool {
	return r.GetID() > 0 && !r.GetDraft() && !r.GetPrerelease() && !r.GetPublishedAt().IsZero() &&
		r.GetTagName() == draftTag && r.GetName() == draftTag && strings.TrimSpace(r.GetBody()) == "Signed delivery"
}

func signedAssetIDs(t *testing.T, r *github.RepositoryRelease, files []string) map[string]int64 {
	t.Helper()
	if !signedPublication(r) || len(r.Assets) != len(files) {
		t.Fatal("expected a published stable release with the complete signed inventory")
	}
	ids := make(map[string]int64, len(files))
	for _, asset := range r.Assets {
		name := asset.GetName()
		if !slices.Contains(files, name) || ids[name] != 0 || asset.GetID() <= 0 || asset.GetState() != "uploaded" {
			t.Fatal("unexpected recovered release asset")
		}
		ids[name] = asset.GetID()
	}

	return ids
}

func signDelivery(t *testing.T, binary, dir, keys, head string) []string {
	t.Helper()
	payload := "source=" + head + "\n"
	for name, data := range map[string]string{
		"payload.txt": payload, "notes.md": "Signed delivery\n",
		"checksums.sha256": fmt.Sprintf("%x  payload.txt\n", sha256.Sum256([]byte(payload))),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// #nosec G204 G702 -- operator-selected test CLI or frozen local build, isolated ephemeral signing key.
	cmd := exec.CommandContext(workContext(t), binary, "release", "sign", "--method=kms", "--key", filepath.Join(keys, "cosign.key"),
		"--checksums-file", "checksums.sha256", "--file", "payload.txt")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "COSIGN_PASSWORD=", "FORGE_CI_COSIGN_TRANSPARENCY=none"}
	if err := cmd.Run(); err != nil {
		t.Fatalf("sign delivery: %v", err)
	}

	return []string{"payload.txt", "payload.txt.sigstore.json", "checksums.sha256", "checksums.sha256.sigstore.json"}
}

func verifyDelivery(ctx context.Context, t *testing.T, dir, keys string) {
	t.Helper()
	for _, name := range []string{"payload.txt", "checksums.sha256"} {
		path := filepath.Join(dir, name)
		if err := live.VerifyCosignBlob(ctx, path, path+".sigstore.json", filepath.Join(keys, "cosign.pub")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOfflineGitHubDraftArchive(t *testing.T) {
	payload := []byte("source=head\n")
	other := []byte("source=else\n")
	archive := artifactZip(t, map[string][]byte{"payload.txt": payload}, "")
	if !matchesDraftArchive(archive, payload, "head") || matchesDraftArchive(archive, other, "head") ||
		matchesDraftArchive(archive, payload, "else") || matchesDraftArchive(artifactZip(t, map[string][]byte{"payload.txt": other}, ""), payload, "head") {
		t.Fatal("expected the archive and surviving asset to identify the tagged commit")
	}
}

func TestOfflineGitHubDraftPublication(t *testing.T) {
	release := github.RepositoryRelease{ID: 19, TagName: draftTag, Name: new(draftTag), Body: new("Signed delivery\n"),
		PublishedAt: &github.Timestamp{Time: time.Unix(1, 0)}}
	if !signedPublication(&release) {
		t.Fatal("rejected stable publication")
	}
	for name, change := range map[string]func(*github.RepositoryRelease){
		"checkpoint title": func(r *github.RepositoryRelease) { r.Name = new("checkpoint-7-1") },
		"changed notes":    func(r *github.RepositoryRelease) { r.Body = new("other delivery") },
		"draft":            func(r *github.RepositoryRelease) { r.Draft = true },
		"prerelease":       func(r *github.RepositoryRelease) { r.Prerelease = true },
		"unpublished":      func(r *github.RepositoryRelease) { r.PublishedAt = nil },
	} {
		invalid := release
		change(&invalid)
		if signedPublication(&invalid) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestOfflineGitHubSignedDelivery(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to check the signed delivery fixture")
	}
	if _, err := exec.LookPath("cosign"); err != nil {
		t.Skip("cosign is required to exercise the signed delivery fixture")
	}
	keys, dir := ephemeralSigningDir(t), t.TempDir()
	signDelivery(t, binary, dir, keys, strings.Repeat("a", 40))
	verifyDelivery(workContext(t), t, dir, keys)
	payload := filepath.Join(dir, "payload.txt")
	if err := live.VerifyCosignBlob(workContext(t), payload, filepath.Join(dir, "checksums.sha256.sigstore.json"), filepath.Join(keys, "cosign.pub")); err == nil {
		t.Fatal("accepted the checksums signature for a different payload")
	}
	other := filepath.Join(ephemeralSigningDir(t), "cosign.pub")
	if err := live.VerifyCosignBlob(workContext(t), payload, payload+".sigstore.json", other); err == nil {
		t.Fatal("accepted the signed payload under an unrelated key")
	}
}
