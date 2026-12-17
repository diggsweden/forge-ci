// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestForgejoRelease_RerunAfterInterruption(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, driver *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		recoverGoRelease(t, driver, layer, opts, live.AfterPreparation)
	})
}

func TestForgejoRelease_RerunAfterBuild(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, driver *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		recoverGoRelease(t, driver, layer, opts, live.AfterBuild)
	})
}

func TestForgejoRelease_InterruptedRecovery(t *testing.T) {
	forForgejoConsumer(t, recoverNextPatch)
}

func recoverNextPatch(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
	t.Helper()
	ctx, stop := interruptGoRelease(t, d, layer, opts, live.AfterBuild)
	first := stop.checkpoint.Run
	if err := d.ConfigureAuth(ctx, first.Repo, nil, map[string]string{"HANDOFF_RELEASED": "yes"}); err != nil {
		t.Fatal(err)
	}
	next, dir, mirror := nextForgejoGoRelease(t, d, first, stop.prepared, stop.requester, stop.bot)
	if problem := goRecoveryProblem(fixtureGit(ctx, t, d, mirror), next.HeadSHA, next.Release.Commit, nextReleaseTag); problem != "" {
		t.Fatal(problem)
	}
	verifyJobMarker(t, d, next, "Prepare: release commit and tag",
		"Release request signature verified: release-request/"+nextReleaseTag+" -> "+nextReleaseTag, layer.RunnerTags)
	if err := d.VerifyNextPatchHistory(ctx, first, next); err != nil {
		t.Fatal(err)
	}
	ids, err := d.RunArtifacts(ctx, first, "release-changelog", "build-dist")
	if err != nil || ids["build-dist"] != stop.buildID {
		t.Fatalf("interrupted run lost its unsigned handoff %d: %v", stop.buildID, err)
	}
	fresh, err := d.RunArtifacts(ctx, next, "release-changelog", "build-dist", "signed-dist")
	if err != nil || fresh["build-dist"] == stop.buildID {
		t.Fatalf("expected a fresh build and signed handoff for %s: %v", nextReleaseTag, err)
	}
	unsigned := releaseArtifact(t, d, next, fresh["build-dist"], goBuildFiles(next))
	checkGoHandoff(t, d, next, unsigned, fresh["signed-dist"], dir)
	for _, asset := range next.Release.Assets {
		if strings.Contains(asset.Name, strings.TrimPrefix(releaseTag, "v")) {
			t.Fatalf("%s offers an asset named for the interrupted version: %s", nextReleaseTag, asset.Name)
		}
	}
	git := fixtureGit(ctx, t, d, stop.mirror)
	if git("ls-remote", "--refs", "--sort=refname", "origin", "refs/tags/"+releaseTag, "refs/tags/release-request/"+releaseTag) !=
		git("for-each-ref", "--format=%(objectname)%09%(refname)", "refs/tags") {
		t.Fatal("patch recovery changed the interrupted request or prepared tag")
	}
	if err := d.VerifyOwnerInventory(ctx, stop.packages); err != nil {
		t.Fatal(err)
	}
}

type interruptedGoRelease struct {
	checkpoint     live.ReleaseCheckpoint
	requester, bot *live.SSHSigner
	prepared, refs string
	mirror         string
	buildID        int64
	unsigned       map[string][]byte
	packages       live.PackageInventory
}

func interruptGoRelease(t *testing.T, driver *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts, stage live.ReleaseStage) (context.Context, interruptedGoRelease) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 40*time.Minute)
	t.Cleanup(cancel)
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	files := buildLabOverlays(t, suite.session, driver, "go", "e2e-go-cli", requester.AllowedSigners)
	setup, bot := prepareRelease(t, driver, "go", "e2e-go-cli", files, releaseOptions{objectFormat: opts.ObjectFormat})
	if bot == nil {
		bot = provisionedReleaseSigner(t)
	}
	addReleaseCheckpoint(t, files, stage)
	repo := live.NewScratchRepo(ctx, t, driver, "release-recovery", opts)
	setup(ctx, t, driver, &repo)
	before, err := driver.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}

	trigger := live.Trigger{
		Kind: live.TriggerTag, BaseBranch: "main", Workflow: "release-workflow.yml",
		Tag: "release-request/" + releaseTag, SigningKeyPEM: requester.PrivateKeyPEM, Overlays: files,
	}
	trigger.HeadSHA, err = driver.PushTree(ctx, repo, fixturePath(t, "go-cli"), trigger)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := driver.WaitReleaseCheckpoint(ctx, repo, trigger, layer.RunnerTags, stage)
	if err != nil {
		t.Fatalf("release checkpoint at %s: %v", trigger.HeadSHA, err)
	}
	t.Logf("request=%s run=%s %s", trigger.HeadSHA, checkpoint.Run.ID, checkpoint.Run.WebURL)
	var buildID int64
	var unsigned map[string][]byte
	if stage == live.AfterBuild {
		ids, inventoryErr := driver.RunArtifacts(ctx, checkpoint.Run, "release-changelog", "build-dist")
		if inventoryErr != nil {
			t.Fatal(inventoryErr)
		}
		buildID = ids["build-dist"]
		// Forgejo 17 retires earlier artifacts on rerun. Capture the
		// original bytes while the inventory still binds them to this run.
		unsigned = releaseArtifact(t, driver, checkpoint.Run, buildID, goBuildFiles(checkpoint.Run))
	}
	mirror := t.TempDir()
	prepared := checkReleaseRefs(t, driver, checkpoint.Run, mirror)
	git := fixtureGit(ctx, t, driver, mirror)
	if problem := goRecoveryProblem(git, checkpoint.Run.HeadSHA, prepared, releaseTag); problem != "" {
		t.Fatal(problem)
	}
	refs := git("for-each-ref", "--format=%(objectname)%09%(refname)", "refs/heads", "refs/tags")
	if git("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/main" {
		t.Fatal("unexpected branch at release checkpoint")
	}
	if err = driver.CancelPreparedRelease(ctx, checkpoint); err != nil {
		t.Fatal(err)
	}
	if err = driver.VerifyOwnerInventory(ctx, before); err != nil {
		t.Fatal(err)
	}
	// Compare annotated tag objects, not just the commits they peel to.
	if git("ls-remote", "--refs", "--sort=refname", "origin", "refs/heads/*", "refs/tags/*") != refs {
		t.Fatal("cancellation changed the prepared release history")
	}
	allowed := filepath.Join(t.TempDir(), "allowed_signers")
	if err = os.WriteFile(allowed, []byte(requester.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", "refs/tags/"+trigger.Tag)
	checkReleaseSigner(ctx, t, mirror, prepared, "refs/tags/"+releaseTag, bot)
	verifyJobMarker(t, driver, checkpoint.Run, "Prepare: release commit and tag",
		"Release request signature verified: "+trigger.Tag+" -> "+releaseTag, layer.RunnerTags)

	return ctx, interruptedGoRelease{
		checkpoint: checkpoint, requester: requester, bot: bot, prepared: prepared,
		refs: refs, mirror: mirror, buildID: buildID, unsigned: unsigned, packages: before,
	}
}

func recoverGoRelease(t *testing.T, driver *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts, stage live.ReleaseStage) {
	t.Helper()
	ctx, stop := interruptGoRelease(t, driver, layer, opts, stage)
	repo := stop.checkpoint.Run.Repo
	result, err := driver.RerunPreparedRelease(ctx, stop.checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err = driver.VerifyOnlyRelease(ctx, repo, releaseTag); err != nil {
		t.Fatal(err)
	}
	result.Release = live.VerifyReleaseAssets(ctx, t, driver, repo, releaseTag, signedAssets())
	final, dir := checkDelivery(t, driver, releaseCase{kind: "go", fixture: "go-cli"}, result, stop.bot, releaseTag)
	if stage == live.AfterBuild {
		ids, inventoryErr := driver.RunArtifacts(ctx, result, "signed-dist")
		if inventoryErr != nil {
			t.Fatal(inventoryErr)
		}
		checkGoHandoff(t, driver, result, stop.unsigned, ids["signed-dist"], dir)
		t.Logf("verified original build-dist %d against signed-dist %d", stop.buildID, ids["signed-dist"])
	} else {
		checkForgejoGoInventory(t, result, dir)
	}
	git := fixtureGit(ctx, t, driver, stop.mirror)
	if final != stop.prepared || git("ls-remote", "--refs", "--sort=refname", "origin", "refs/heads/*", "refs/tags/*") != stop.refs {
		t.Fatal("rerun changed the request, prepared commit or release tag")
	}
	if err := driver.VerifyOwnerInventory(ctx, stop.packages); err != nil {
		t.Fatal(err)
	}
	t.Logf("recovered run=%s prepared=%s release=%s", result.ID, stop.prepared, result.Release.HTMLURL)
}

func goRecoveryProblem(git func(...string) string, head, final, tag string) string {
	const log = "CHANGELOG.md"
	if changed := git("diff", "--no-renames", "--name-only", "-z", head, final); changed != log+"\x00" {
		return tag + ": expected only CHANGELOG.md to change"
	}
	var before string
	if git("ls-tree", head, "--", log) != "" {
		before = git("show", head+":"+log)
	}
	if !changelogGainedVersion(before, git("show", final+":"+log), strings.TrimPrefix(tag, "v")) {
		return "CHANGELOG.md did not gain a whole-version mention of " + tag
	}

	return ""
}

func changelogGainedVersion(before, after, version string) bool {
	mention := regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(version) + `([^0-9.+-]|$)`)

	return len(mention.FindAllString(after, -1)) > len(mention.FindAllString(before, -1))
}

// Preserve direct dependencies so the original outputs remain available.
func addReleaseCheckpoint(t *testing.T, files map[string]string, stage live.ReleaseStage) {
	t.Helper()
	const path = ".forgejo/workflows/release-workflow.yml"
	target := `  build:
    name: "Build: release files"
    needs: prepare`
	producer := "prepare"
	dependent := strings.Replace(target, "needs: prepare", "needs: [prepare, release-checkpoint]", 1)
	image := "GO_IMAGE"
	if stage == live.AfterNPMBuild {
		image = "NPM_IMAGE"
	}
	if stage == live.AfterBuild || stage == live.AfterNPMBuild {
		producer = "build"
		target = `  sign-and-publish:
    name: "Publish: signed release"
    needs: [prepare, build]
    if: ${{ needs.prepare.result == 'success' && needs.build.result == 'success' }}`
		dependent = strings.Replace(target, "[prepare, build]", "[prepare, build, release-checkpoint]", 1)
		dependent = strings.Replace(dependent, " }}", " && needs.release-checkpoint.result == 'success' }}", 1)
	}
	if strings.Count(files[path], target) != 1 {
		t.Fatalf("expected one release handoff after %s", producer)
	}
	hold := `  release-checkpoint:
    needs: ` + producer + `
    runs-on: ${{ fromJSON(vars.CI_RUNNER_LABEL) }}
    container:
      image: `
	files[path] = strings.Replace(files[path], target, hold+pinnedImage(t, image)+`
    timeout-minutes: 5
    steps:
      - shell: bash
        env:
          RELEASED: ${{ vars.HANDOFF_RELEASED }}
        run: |
          set -eu
          if [ "$RELEASED" = yes ]; then exit 0; fi
          sleep 240
          exit 42

`+dependent, 1)
}
