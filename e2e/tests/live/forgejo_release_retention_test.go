// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestForgejoRelease_ConsecutiveRetention(t *testing.T) {
	forForgejoConsumer(t, checkForgejoRetention)
}

func checkForgejoRetention(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE") != "1" {
		t.Fatal("consecutive retention requires disposable Forgejo release keys")
	}
	ctx := workContext(t)
	test := releaseCase{label: "next-retention", fixture: "go-cli", kind: "go", options: releaseOptions{keepLatest: true}}
	first, requester, bot := startConsumerRelease(t, d, test, opts)
	final, before := checkDelivery(t, d, test, first, bot, releaseTag)
	verifyJobMarker(t, d, first, "Publish: release", "deleted 0 files", layer.RunnerTags)
	checkForgejoGoInventory(t, first, before)
	original := publishedHashes(t, first.Release, before)

	next, after, _ := nextForgejoGoRelease(t, d, first, final, requester, bot)
	checkForgejoGoInventory(t, next, after)
	verifyJobMarker(t, d, next, "Publish: release", "deleted 2 files", layer.RunnerTags)

	// Only the executables expire. Both detached signatures must survive.
	delete(original, "e2e-go-cli-linux-amd64")
	delete(original, "e2e-go-cli-linux-arm64")
	again := live.VerifyReleaseAssets(ctx, t, d, first.Repo, releaseTag, signedAssets())
	requireStableForgejoRelease(t, again)
	if again.Name != first.Release.Name || again.Body != first.Release.Body ||
		!maps.Equal(original, publishedHashes(t, again, t.TempDir())) {
		t.Fatal("expected the original release metadata and all original bytes except the two executables")
	}
}

func nextForgejoGoRelease(t *testing.T, d *live.ForgejoDriver, first live.RunResult, final string, requester, bot *live.SSHSigner) (live.RunResult, string, string) {
	t.Helper()
	ctx := workContext(t)
	repo := first.Repo
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	request := git("rev-parse", "refs/tags/release-request/"+releaseTag)
	tag := git("rev-parse", "refs/tags/"+releaseTag)
	head := commitNextCandidate(t, d, dir, final)
	git("push", "origin", "HEAD:refs/heads/main")
	nextRequest := pushVersionRequest(t, d, dir, requester, nextReleaseTag)
	next := lifecycleRun(t, d, repo, head, live.Trigger{
		Kind: live.TriggerTag, Tag: "release-request/" + nextReleaseTag, Workflow: "release-workflow.yml", BaseBranch: "main",
	})
	if next.ID == first.ID {
		t.Fatal("second request reused the first workflow run")
	}
	next.Release = live.VerifyReleaseAssets(ctx, t, d, repo, nextReleaseTag, signedAssets())
	test := releaseCase{kind: "go", fixture: "go-cli"}
	nextFinal, after := checkDelivery(t, d, test, next, bot, releaseTag, nextReleaseTag)
	next.Release.Commit = nextFinal

	mirror := verifyConsecutiveRefs(t, d, repo, requester, map[string]string{
		"refs/tags/" + releaseTag:                     tag,
		"refs/tags/release-request/" + releaseTag:     request,
		"refs/tags/release-request/" + nextReleaseTag: nextRequest,
		"refs/heads/main":                             nextFinal,
	})

	return next, after, mirror
}

func checkForgejoGoInventory(t *testing.T, run live.RunResult, dir string) {
	t.Helper()
	requireStableForgejoRelease(t, run.Release)
	bundle := run.Repo.Name + "-" + strings.TrimPrefix(run.Release.TagName, "v") + "-sboms.tar.gz"
	verifyFileSignatures(workContext(t), t, run.Release, dir, []string{"e2e-go-cli-linux-amd64", "e2e-go-cli-linux-arm64", bundle})
}
