// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// The first grant is preparation only. A single-release provisioner that
// ignores an unknown kind or returns success without approval must not pass.
const (
	npmPrepare = "external-npm-prepare"
	npmRecover = "external-npm-recovery"
)

func approvedNPMStage(out []byte, kind string, id int64, sha string) bool {
	return string(out) == fmt.Sprintf("approved %s %d %s\n", kind, id, sha)
}

func TestForgejoRelease_InterruptedNPMRecovery(t *testing.T) {
	if os.Getenv("FORGE_CI_E2E_EXTERNAL_RELEASE") != "1" || os.Getenv("FORGE_CI_E2E_EXTERNAL_PACKAGES") != "npm-recovery" {
		t.Skip("requires external npm recovery admission")
	}
	requiredEnv(t, "PROVISION_RELEASE")
	source, private := reviewedConsumer(t)
	if !private {
		t.Fatal("npm recovery requires a private consumer")
	}
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo")
			}
			recoverExternalNPM(t, d, source)
		})
	}
}

func recoverExternalNPM(t *testing.T, d *live.ForgejoDriver, source live.ExternalConsumer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 60*time.Minute)
	t.Cleanup(cancel)
	layer := publishedLayerFor(t, suite.session, d)
	bot := provisionedReleaseSigner(t)
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{".forge-ci/allowed_signers": requester.AllowedSigners}
	setup, _ := prepareRelease(t, d, "npm", "consumer", files, releaseOptions{external: true, npmRecovery: true})
	addReleaseCheckpoint(t, files, live.AfterNPMBuild)
	c := source.StageFileRelease(t, d, layer, files, live.NPMPackages)
	repo := live.NewScratchRepo(ctx, t, d, "npm-recovery", c.RepoOpts(true))
	dir := admitExternalRelease(t, d, &repo, c, layer, setup)
	inventory := beforeExternalPackages(t, d, repo, c.Packages, live.NPMPackages)
	request := pushVersionRequest(t, d, dir, requester, releaseTag)
	trigger := live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Workflow: c.Workflow, HeadSHA: c.Main, Tag: "release-request/" + releaseTag}
	stop, err := d.WaitReleaseCheckpoint(ctx, repo, trigger, layer.RunnerTags, live.AfterNPMBuild)
	if err != nil {
		t.Fatal(err)
	}
	first := stop.Run
	unsigned := []string{"release-changelog", "release-version-node", "build-dist"}
	ids, err := d.RunArtifacts(ctx, first, unsigned...)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.CancelPreparedRelease(ctx, stop); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyOwnerInventory(ctx, inventory.before); err != nil {
		t.Fatal(err)
	}
	mirror := t.TempDir()
	prepared := checkReleaseRefs(t, d, first, mirror)
	checkExternalRequest(ctx, t, d, mirror, releaseTag, request, c.Main, requester.AllowedSigners)
	checkReleaseSigner(ctx, t, mirror, prepared, "refs/tags/"+releaseTag, bot)
	verifyJobMarker(t, d, first, "Prepare: release commit and tag",
		"Release request signature verified: "+trigger.Tag+" -> "+releaseTag, layer.RunnerTags)
	read := fixtureGit(ctx, t, d, mirror)
	tag := read("rev-parse", "refs/tags/"+releaseTag)

	// Advance main without checking out or modifying reviewed consumer files.
	git := fixtureGit(ctx, t, d, dir)
	git("fetch", "origin", "main")
	head := git("commit-tree", prepared+"^{tree}", "-p", prepared, "-m", "fix: request next release")
	git("update-ref", "refs/heads/main", head, c.Main)
	git("push", "origin", "HEAD:refs/heads/main")
	t.Setenv("FORGE_CI_E2E_STAGED_COMMIT", head)
	provisionRelease(ctx, t, d, repo, npmRecover)
	if err = d.VerifyOwnerInventory(ctx, inventory.before); err != nil {
		t.Fatal(err)
	}
	if err = d.ConfigureAuth(ctx, repo, nil, map[string]string{"HANDOFF_RELEASED": "yes"}); err != nil {
		t.Fatal(err)
	}
	inventory.tag = nextReleaseTag
	nextRequest := pushVersionRequest(t, d, dir, requester, nextReleaseTag)
	trigger.Tag = "release-request/" + nextReleaseTag
	next := lifecycleRun(t, d, repo, head, trigger)
	checkExternalPackages(t, d, repo, c.Packages, live.NPMPackages, inventory)
	verifyJobMarker(t, d, next, "Prepare: release commit and tag",
		"Release request signature verified: "+trigger.Tag+" -> "+nextReleaseTag, layer.RunnerTags)
	next.Release = live.VerifyReleaseAssets(ctx, t, d, repo, nextReleaseTag, signedAssets())
	requireStableForgejoRelease(t, next.Release)
	if err = d.VerifyNextPatchHistory(ctx, first, next); err != nil {
		t.Fatal(err)
	}
	retained, err := d.RunArtifacts(ctx, first, unsigned...)
	if err != nil || !maps.Equal(retained, ids) {
		t.Fatalf("interrupted npm handoff changed during recovery: %v", err)
	}
	after := t.TempDir()
	final := checkDeliveryRefs(t, d, next, after, []string{releaseTag, nextReleaseTag})
	checkReleaseSigner(ctx, t, after, final, "refs/tags/"+nextReleaseTag, bot)
	verifyConsecutiveRefs(t, d, repo, requester, map[string]string{
		"refs/tags/" + releaseTag: tag, "refs/tags/release-request/" + releaseTag: request,
		"refs/tags/release-request/" + nextReleaseTag: nextRequest, "refs/heads/main": final,
	})
	if problem := npmPatchProblem(fixtureGit(ctx, t, d, after), c.NPMDirectories, head, final); problem != "" {
		t.Fatal(problem)
	}
	jobs, err := d.ReleaseJobs(ctx, next, layer.RunnerTags, "Build: release files")
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"release-checkpoint", "Check: packages", "Publish: package", "Publish: release"} {
		if !slices.Contains(jobs.Tasks, job) {
			t.Fatalf("missing successful %s task", job)
		}
	}
	want := slices.Concat(unsigned, []string{"signed-dist"})
	for i := range c.Packages {
		want = append(want, fmt.Sprintf("npm-%d", i))
	}
	fresh, err := d.RunArtifacts(ctx, next, want...)
	if err != nil || fresh["build-dist"] == ids["build-dist"] {
		t.Fatalf("expected a fresh npm build and signed handoff: %v", err)
	}
	for _, asset := range next.Release.Assets {
		if strings.Contains(asset.Name, strings.TrimPrefix(releaseTag, "v")) {
			t.Fatalf("asset names the interrupted version: %s", asset.Name)
		}
	}
	checkExternalFiles(t, d, next, final, live.NPMPackages, len(c.Packages))
}

func npmPatchProblem(git func(...string) string, dirs map[string]string, head, final string) string {
	changed := strings.Split(git("diff", "--no-renames", "--name-only", "-z", head, final), "\x00")
	version := strings.TrimPrefix(nextReleaseTag, "v")
	const log = "CHANGELOG.md"
	if !changelogGainedVersion(git("show", head+":"+log), git("show", final+":"+log), version) {
		return "patch changelog did not gain a whole-version mention"
	}
	allowed := map[string]bool{log: true}
	for name, dir := range dirs {
		file := path.Join(dir, "package.json")
		allowed[path.Join(dir, log)] = true
		var manifest struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if !slices.Contains(changed, file) || json.Unmarshal([]byte(git("show", final+":"+file)), &manifest) != nil ||
			manifest.Name != name || manifest.Version != version {
			return fmt.Sprintf("expected %s@%s in updated %s", name, version, file)
		}
		allowed[file] = true
		for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json"} {
			file := path.Join(dir, lock)
			if git("--literal-pathspecs", "ls-tree", head, "--", file) != "" {
				allowed[file] = true
				var locked struct {
					Version string `json:"version"`
				}
				if !slices.Contains(changed, file) || json.Unmarshal([]byte(git("show", final+":"+file)), &locked) != nil || locked.Version != version {
					return fmt.Sprintf("expected %s to advance to %s", file, version)
				}
			}
		}
	}
	for _, file := range changed {
		if file != "" && !allowed[file] {
			return "unexpected npm patch change: " + file
		}
	}

	return ""
}
