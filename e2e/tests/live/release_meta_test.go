// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

const (
	metaArtifact    = "e2e-go-cli"
	metaDeclaration = "artifacts:\n  - name: " + metaArtifact + "\n    project-type: meta\n"
	metaEntry       = "Add the meta release canary"
)

// The consumer still builds its Go binaries. The declaration gives the
// engine no version file to bump and no additional payload to publish.
func TestRelease_Meta(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, fj *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		ctx := workContext(t)
		request, err := live.GenerateSSHSigner("forge-ci-e2e@example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		files := buildLabOverlays(t, suite.session, fj, "go", metaArtifact, request.AllowedSigners)
		files[".forge-ci/artifacts.yml"] = metaDeclaration
		files["CHANGELOG.md"] = "# Changelog\n\n## [Unreleased]\n\n### Added\n\n- " + metaEntry + "\n"
		setup, bot := prepareRelease(t, fj, "go", metaArtifact, files, releaseOptions{objectFormat: opts.ObjectFormat})
		if bot == nil {
			bot = provisionedReleaseSigner(t)
		}
		before, err := fj.OwnerInventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		run := live.RunScenario(ctx, t, fj, live.Scenario{
			Label: "rel-meta", RepoOpts: opts, FixtureDir: fixturePath(t, "go-cli"), BeforePush: setup,
			Trigger: live.Trigger{
				Kind: live.TriggerTag, InitialMessage: "feat: " + metaEntry,
				Workflow: "release-workflow.yml", BaseBranch: "main", Tag: "release-request/" + releaseTag,
				SigningKeyPEM: request.PrivateKeyPEM, Overlays: files, Timeout: 30 * time.Minute,
			},
			ReleaseTag: releaseTag, RequiredAssets: signedAssets(),
		})
		checkMetaJobs(t, fj, run, layer.RunnerTags)
		mirror := t.TempDir()
		released := checkReleaseRefs(t, fj, run, mirror)
		checkReleaseSigner(ctx, t, mirror, released, releaseTag, bot)
		git := fixtureGit(ctx, t, fj, mirror)
		if git("show", run.HeadSHA+":.forge-ci/artifacts.yml") != strings.TrimSpace(metaDeclaration) ||
			git("diff", "--name-only", run.HeadSHA, released) != "CHANGELOG.md" {
			t.Fatal("expected the meta declaration at the request and a changelog-only release commit")
		}
		changelog := git("show", released+":CHANGELOG.md")
		heading := "## [" + strings.TrimPrefix(releaseTag, "v") + "]"
		_, section, ok := strings.Cut(changelog, heading)
		section, _, _ = strings.Cut(section, "\n## ")
		if !ok || !strings.Contains(section, metaEntry) {
			t.Fatal("missing canary entry under the released version")
		}
		run.Release.Commit = released
		checkMetaDelivery(t, fj, run, changelog)
		if err := fj.VerifyOwnerInventory(ctx, before); err != nil {
			t.Fatal(err)
		}
	})
}

func checkMetaJobs(t *testing.T, fj *live.ForgejoDriver, run live.RunResult, labels []string) {
	t.Helper()
	const commitJob = "Prepare: release commit and tag"
	if err := fj.VerifyOnlyRun(workContext(t), run); err != nil {
		t.Fatal(err)
	}
	jobs, err := fj.ReleaseJobs(workContext(t), run, labels, commitJob)
	if err != nil {
		t.Fatal(err)
	}
	// Only the empty matrix row has the bare name. Any family row or
	// additional build, scan or publish job changes this inventory.
	want := []string{
		"Check: release settings", "Check: release API token", "Prepare: version plan",
		"Prepare: changelog", "Prepare: version", commitJob, "Build: release files",
		"Check: signing settings", "Build: release hand-off", "Sign: files and images",
		"Promote: images", "Publish: release", "Publish: tidy up", "Summary: release",
	}
	slices.Sort(want)
	slices.Sort(jobs.Tasks)
	slices.Sort(jobs.Callers)
	if !slices.Equal(jobs.Tasks, want) || !slices.Equal(jobs.Callers, []string{"Prepare: release", "Publish: signed release"}) ||
		!slices.Equal(jobs.Skipped, []string{"Publish: packages"}) {
		t.Fatalf("unexpected meta release jobs: tasks=%q callers=%q skipped=%q", jobs.Tasks, jobs.Callers, jobs.Skipped)
	}
	if !strings.Contains(jobs.Trace, "Meta project type - no version file to update") {
		t.Fatalf("%q did not report processing the meta declaration", commitJob)
	}
}

func checkMetaDelivery(t *testing.T, fj *live.ForgejoDriver, run live.RunResult, changelog string) {
	t.Helper()
	ctx := workContext(t)
	if err := fj.VerifyOnlyRelease(ctx, run.Repo, releaseTag); err != nil {
		t.Fatal(err)
	}
	ids, inventoryErr := fj.RunArtifacts(ctx, run, "release-changelog", "build-dist", "signed-dist")
	if inventoryErr != nil {
		t.Fatal(inventoryErr)
	}
	rendered := releaseArtifact(t, fj, run, ids["release-changelog"], map[string]int64{"CHANGELOG.md": 1 << 20, "commit-msg.txt": 1 << 20})
	if strings.TrimSpace(string(rendered["CHANGELOG.md"])) != changelog {
		t.Fatal("release commit differs from the rendered changelog")
	}
	unsigned := releaseArtifact(t, fj, run, ids["build-dist"], goBuildFiles(run))
	subjects := goBuildSubjects(run)
	dir := verifySignedRelease(ctx, t, run.Release, func(name string) bool { return subjects[name] != "" })
	checkSource(t, readFixtureBytes(t, filepath.Join(dir, "slsa-provenance.intoto.json")), releaseSource(t, fj, run), releaseTag, run.Release.Commit)
	checkGoHandoff(t, fj, run, unsigned, ids["signed-dist"], dir)
}

func releaseArtifact(t *testing.T, fj *live.ForgejoDriver, run live.RunResult, id int64, want map[string]int64) map[string][]byte {
	t.Helper()
	body, err := fj.ArtifactZip(workContext(t), run.Repo, id, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	files, err := live.ReadArtifactZip(body, "", want, 64<<20)
	if err != nil {
		t.Fatalf("artifact %d: %v", id, err)
	}

	return files
}

func goBuildBundle(run live.RunResult) string {
	// The first build may be captured at the checkpoint before publication.
	tag := cmp.Or(run.Release.TagName, releaseTag)

	return run.Repo.Name + "-" + strings.TrimPrefix(tag, "v") + "-sboms.tar.gz"
}

func goBuildSubjects(run live.RunResult) map[string]string {
	bundle := goBuildBundle(run)
	subjects := map[string]string{bundle: bundle}
	for _, platform := range []string{"linux-amd64", "linux-arm64"} {
		name := metaArtifact + "-" + platform
		subjects[name] = platform + "/" + name
	}

	return subjects
}

func goBuildFiles(run live.RunResult) map[string]int64 {
	const sbom = metaArtifact + ".cdx.json"
	build := map[string]int64{
		sbom: 1 << 20, "release-files.json": 1 << 20,
		"checksums.sha256": 1 << 20, "release-notes.md": 1 << 20,
	}
	for _, path := range goBuildSubjects(run) {
		build[path] = 32 << 20
	}
	build[goBuildBundle(run)] = 1 << 20

	return build
}

func checkGoHandoff(t *testing.T, fj *live.ForgejoDriver, run live.RunResult, unsigned map[string][]byte, signedID int64, dir string) {
	t.Helper()
	const sbom = metaArtifact + ".cdx.json"
	bundle := goBuildBundle(run)
	subjects := goBuildSubjects(run)
	final := goBuildFiles(run)
	public := make(map[string]string)
	for _, name := range signedAssets() {
		public[name] = name
		final[name] = 1 << 20
	}
	for name, path := range subjects {
		public[name] = path
		public[name+".sigstore.json"] = path + ".sigstore.json"
		final[path+".sigstore.json"] = 1 << 20
	}
	signed := releaseArtifact(t, fj, run, signedID, final)
	for path, data := range unsigned {
		if path != "release-files.json" && !bytes.Equal(data, signed[path]) {
			t.Fatalf("signing changed %s", path)
		}
	}
	document, err := archivedFile(signed[bundle], sbom, 1<<20)
	if err != nil || !bytes.Equal(document, unsigned[sbom]) {
		t.Fatalf("expected only the consumer's Build SBOM in the bundle: %v", err)
	}
	checkGoPublication(t, run.Release, signed, public, subjects, dir)
}

func checkGoPublication(t *testing.T, rel live.Release, signed map[string][]byte, public, subjects map[string]string, dir string) {
	t.Helper()
	ctx := workContext(t)
	if rel.Draft == nil || *rel.Draft || rel.Prerelease == nil || *rel.Prerelease ||
		strings.TrimSpace(rel.Body) != strings.TrimSpace(string(signed["release-notes.md"])) {
		t.Fatal("expected a stable published release with the signed hand-off's notes")
	}
	for _, asset := range rel.Assets {
		path, ok := public[asset.Name]
		if !ok {
			t.Fatalf("unexpected or repeated public asset %q", asset.Name)
		}
		delete(public, asset.Name)
		if name, ok := strings.CutSuffix(asset.Name, ".sigstore.json"); ok && subjects[name] != "" {
			if _, err := live.DownloadReleaseAsset(ctx, suite.session.HTTP(), asset, dir); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(signed[path], readFixtureBytes(t, filepath.Join(dir, asset.Name))) {
			t.Fatalf("published %s differs from signed hand-off", asset.Name)
		}
	}
	if len(public) != 0 {
		t.Fatalf("missing public assets: %v", slices.Sorted(maps.Keys(public)))
	}
	for name := range subjects {
		path := filepath.Join(dir, name)
		if err := live.VerifyCosignBlob(ctx, path, path+".sigstore.json", requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")); err != nil {
			t.Fatal(err)
		}
	}
}
