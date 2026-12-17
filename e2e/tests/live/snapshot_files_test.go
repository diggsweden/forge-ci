// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestForgejoSnapshot_Files(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo consumer actions")
			}
			layer := publishedLayerFor(t, session, d)
			t.Run(liveCase(t, "public-dispatch-sha1"), func(t *testing.T) {
				dispatchForgejoSnapshotFiles(t, d, layer)
			})
			pairs := []consumerPair{
				{"public-sha1", live.RepoOpts{ObjectFormat: "sha1"}},
				{"private-sha1", live.RepoOpts{Private: true, ObjectFormat: "sha1"}},
				{"private-sha256", live.RepoOpts{Private: true, ObjectFormat: "sha256"}},
			}
			for _, pair := range pairs {
				t.Run(liveCase(t, pair.name), func(t *testing.T) {
					runForgejoSnapshotFiles(t, d, layer, pair.opts)
				})
			}
		})
	}
}

func dispatchForgejoSnapshotFiles(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer) {
	t.Helper()
	ctx := workContext(t)
	repo := live.NewScratchRepo(ctx, t, d, "snapshot-files", live.RepoOpts{ObjectFormat: "sha1"})
	before, err := d.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.SetActions(ctx, repo, false); err != nil {
		t.Fatal(err)
	}
	main, err := d.PushTree(ctx, repo, fixturePath(t, "go-cli"), live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "main",
		Overlays: map[string]string{".forgejo/workflows/test-snapshot-files.yml": forgejoFilesCaller(t, layer)},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Only the dispatched branch has the declaration read by the caller.
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	git("switch", "-c", "development", main)
	if err = os.MkdirAll(filepath.Join(dir, ".forge-ci"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, ".forge-ci/artifacts.yml"), []byte(snapshotDeclaration), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".forge-ci/artifacts.yml")
	git("commit", "-m", "feat: declare the development CLI")
	head := git("rev-parse", "HEAD")
	git("push", "origin", "development")
	refs := map[string]string{"main": main, "development": head}
	if err = d.VerifyDevelopmentRefs(ctx, repo, refs); err != nil {
		t.Fatal(err)
	}
	if err = d.SetActions(ctx, repo, true); err != nil {
		t.Fatal(err)
	}
	if err = d.ConfigureAuth(ctx, repo, nil, map[string]string{"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags)}); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyNoReleaseAuthority(ctx, repo); err != nil {
		t.Fatal(err)
	}
	run, err := d.DispatchSnapshotFiles(ctx, repo, "development", head)
	if err != nil || !run.Succeeded() {
		t.Fatalf("snapshot dispatch %s: %s: %v; %s", run.WebURL, run.Status, err, run.FailureMarkers())
	}
	bundle := "snapshot-images-files-cli-0.0.0-snapshot-development-" + head[:7]
	ids, err := d.RunArtifacts(ctx, run, "snapshot-images-plan", "snapshot-images", bundle)
	if err != nil {
		t.Fatal(err)
	}
	checkForgejoSnapshotFiles(t, d, run, ids, bundle, "development", head)
	if err = d.VerifyOnlyRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, refs); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyNoReleaseAuthority(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyOwnerInventory(ctx, before); err != nil {
		t.Fatal(err)
	}
}

func runForgejoSnapshotFiles(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
	t.Helper()
	ctx := workContext(t)
	workflow := forgejoFilesWorkflow(t, layer, "snapshot-check", "snapshot-check")
	trigger := live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "snapshot-check", Workflow: "snapshot.yml", Timeout: 25 * time.Minute,
		Overlays: map[string]string{".forgejo/workflows/snapshot.yml": workflow, ".forge-ci/artifacts.yml": snapshotDeclaration},
	}
	before, err := d.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run := live.RunScenario(ctx, t, d, live.Scenario{
		Label: "snapshot-files", RepoOpts: opts, FixtureDir: fixturePath(t, "go-cli"), Trigger: trigger,
		Vars: map[string]string{"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags)},
	})
	bundle := "snapshot-images-files-cli-0.0.0-snapshot-snapshot-check-" + run.HeadSHA[:7]
	ids, err := d.VerifyUnpublished(ctx, run, trigger, before, "snapshot-images-plan", "snapshot-images", bundle)
	if err != nil {
		t.Fatal(err)
	}
	checkForgejoSnapshotFiles(t, d, run, ids, bundle, "snapshot-check", run.HeadSHA)
}

func TestGitLabSnapshot_Files(t *testing.T) {
	runGitLabSnapshotFiles(t, live.RepoOpts{Private: true, ObjectFormat: "sha1"})
}

func TestGitLabSnapshot_FilesPublicSHA1(t *testing.T) {
	runGitLabSnapshotFiles(t, live.RepoOpts{ObjectFormat: "sha1"})
}

func runGitLabSnapshotFiles(t *testing.T, opts live.RepoOpts) {
	t.Helper()
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, tags string) {
		t.Helper()
		policy := gitlabFilesPolicy(t, gl, tags, "snapshot-check")
		repo := live.NewScratchRepo(workContext(t), t, gl, "snapshot-files", opts)
		files := map[string]string{".forge-ci/artifacts.yml": snapshotDeclaration}
		run, head := requestSnapshot(t, gl, repo, fixturePath(t, "go-cli"), files, policy, "", "")
		out, err := gl.Snapshot(workContext(t), repo, run, head, "Snapshot: files cli")
		if err != nil {
			t.Fatal(err)
		}
		if want := "cli-0.0.0-snapshot-snapshot-check-" + head[:7] + ".zip"; out.BundleFilename != want {
			t.Fatalf("file job archive %q, want %q", out.BundleFilename, want)
		}
		checkSnapshotFiles(t, out, "snapshot-files/cli/", "snapshot-check", head)
		if err = gl.VerifyDevelopmentRefs(workContext(t), repo, map[string]string{"main": run.HeadSHA, "snapshot-check": head}); err != nil {
			t.Fatal(err)
		}
	})
}

func gitlabFilesPolicy(t *testing.T, gl *live.GitLabDriver, tags, branch string) string {
	t.Helper()
	image := pinnedImage(t, "GO_IMAGE")
	layer := publishedLayerFor(t, suite.session, gl)
	template := layerFile(t, layer, "examples/go-cli/gitlab/snapshot-files-policy.yml")

	return strings.NewReplacer(
		"registry.gitlab.example.com", registryHost(t, gl),
		"gitlab.example.com", layer.Host,
		"team/ci/forge-ci", layer.OwnerRepo,
		"PIN_FORGE_CI_SHA", layer.SHA,
		"branch: development", "branch: "+branch,
		"registry.example.com/team/check-tools@sha256:PIN_IMAGE_DIGEST", image,
		"ghcr.io/diggsweden/forge-ci-runtime-go-1.27@sha256:PIN_GO_IMAGE_DIGEST", image,
		"publish-files: true", "publish-files: true\n      runner-tags: "+tags,
	).Replace(template)
}

const snapshotDeclaration = `sign:
  method: sigstore
artifacts:
  - name: cli
    project-type: go
    sboms: none
    config:
      build-mode: artifact-first
      platforms: linux/amd64,linux/arm64
`

func checkForgejoSnapshotFiles(t *testing.T, d *live.ForgejoDriver, run live.RunResult, ids map[string]int64, bundle, branch, head string) {
	t.Helper()
	out := forgejoSnapshotArtifacts(t, d, run, ids, head)
	var err error
	out.Bundle, err = d.ArtifactZip(workContext(t), run.Repo, ids[bundle], 32<<20)
	if err != nil {
		t.Fatal(err)
	}
	checkSnapshotFiles(t, out, "", branch, head)
}

func forgejoFilesCaller(t *testing.T, layer live.PublishedLayer) string {
	t.Helper()
	template := layerFile(t, layer, "examples/go-cli/forgejo/test-snapshot-files.yml")

	return strings.NewReplacer(
		"OWNER/forge-ci", layer.OwnerRepo, "PIN_FORGE_CI_SHA", layer.SHA,
		"REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST", pinnedImage(t, "GO_IMAGE"),
	).Replace(template)
}

func forgejoFilesWorkflow(t *testing.T, layer live.PublishedLayer, trigger, source string) string {
	t.Helper()
	if source == trigger {
		source = "${{ forgejo.ref_name }}"
	}

	return strings.NewReplacer(
		"  workflow_dispatch:", "  push:\n    branches: ["+trigger+"]",
		"${{ forgejo.ref_name }}", source,
	).Replace(forgejoFilesCaller(t, layer))
}

func checkSnapshotFiles(t *testing.T, out live.SnapshotArtifacts, root, branch, head string) {
	t.Helper()
	if !sameSnapshotJSON(out.Receipts, "[]") {
		t.Fatal("expected empty snapshot image inventory")
	}
	if err := verifySnapshotFiles(out.Plan, out.Bundle, root, branch, head, out.Epoch); err != nil {
		t.Fatal(err)
	}
}

// The fixture has no earlier version tag. Derive the expected plan from
// its declaration and the forge's source commit, never from the child job.
func verifySnapshotFiles(plan, bundle []byte, root, branch, head string, epoch int64) error {
	if len(head) != 40 && len(head) != 64 {
		return live.ErrVerification
	}
	tag := branchSnapshotTag(branch, head)
	expected := fmt.Sprintf(`{
		"version":1,"enabled":false,"source_sha":%q,"source_branch":%q,
		"base_version":"0.0.0","source_date_epoch":"%d","tag":%q,
		"artifacts":[],"builds":[],"images":[],
		"files":[{"name":"cli","project_type":"go","working_directory":".","sboms":"none",
			"go_build_mode":"artifact-first","build_artifact_name":"cli-go-build-artifacts",
			"build_sbom_artifact_name":"cli-go-build-sbom",
			"go":{"platforms":"linux/amd64,linux/arm64","build_mode":"artifact-first"}}]
	}`, head, branch, epoch, tag)
	if !sameSnapshotJSON(plan, expected) {
		return fmt.Errorf("file snapshot plan differs from declaration at %s: %w", head, live.ErrVerification)
	}
	receipt := root + "snapshot-files.json"
	files, err := live.ReadArtifactZip(bundle, "", map[string]int64{
		receipt: 16 << 10, root + "linux-amd64/cli-linux-amd64": 16 << 20, root + "linux-arm64/cli-linux-arm64": 16 << 20,
	}, 32<<20)
	if err != nil {
		return err
	}
	var entries []string
	for _, platform := range []struct {
		arch    string
		machine elf.Machine
	}{{"amd64", elf.EM_X86_64}, {"arm64", elf.EM_AARCH64}} {
		path := fmt.Sprintf("linux-%[1]s/cli-linux-%[1]s", platform.arch)
		data := files[root+path]
		if err := live.VerifyStaticELF(data, platform.machine); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		entries = append(entries, fmt.Sprintf(`{"path":%q,"sha256":"%x","size":%d,"mode":"0755"}`, path, sha256.Sum256(data), len(data)))
	}
	want := fmt.Sprintf(`{"version":1,"source_sha":%q,"source_branch":%q,
		"snapshot_version":"0.0.0-snapshot-%s-%s","name":"cli","project_type":"go",
		"signing":"NONE","files":[%s]}`, head, branch, branch, head[:7], strings.Join(entries, ","))
	if !sameSnapshotJSON(files[receipt], want) {
		return fmt.Errorf("unsigned file receipt differs from source or delivered bytes: %w", live.ErrVerification)
	}

	return nil
}

func sameSnapshotJSON(data []byte, expected string) bool {
	var got, want any

	return json.Unmarshal(data, &got) == nil && json.Unmarshal([]byte(expected), &want) == nil && reflect.DeepEqual(got, want)
}

func TestOfflineSnapshotFiles(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY for snapshot file verification")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixturePath(t, "go-cli"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "artifacts.yml"), []byte(snapshotDeclaration), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(tool string, args ...string) string {
		t.Helper()
		// #nosec G702 -- operator-selected test CLI or local Git, fixed fixture arguments.
		cmd := exec.CommandContext(workContext(t), tool, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GOPROXY=off", "CGO_ENABLED=0", "GIT_CONFIG_GLOBAL=/dev/null", "FORGE_CI_PROVIDER=gitlab", "GOMAXPROCS=2"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}

		return strings.TrimSpace(string(out))
	}
	run("git", "init", "-b", "snapshot-check")
	run("git", "add", ".")
	run("git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "snapshot")
	head := run("git", "rev-parse", "HEAD")
	epoch, err := strconv.ParseInt(run("git", "show", "-s", "--format=%ct"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	run(binary, "container", "snapshot-images", "plan", "--file", "artifacts.yml", "--branch", "snapshot-check", "--source-sha", head, "--publish-files", "--output", "plan.json", "--runner-input", "runner-tags=[]")
	run(binary, "container", "snapshot-images", "build-files", "--image-plan", "plan.json", "--name", "cli", "--output-dir", "snapshot-files")
	plan := readFixtureBytes(t, filepath.Join(dir, "plan.json"))
	if err = os.WriteFile(filepath.Join(dir, "npm.yml"), []byte(npmDevelopmentPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	run(binary, "container", "snapshot-images", "plan", "--file", "npm.yml", "--branch", "snapshot-check",
		"--source-sha", head, "--image-repository", "registry.example.org/account/project", "--publish", "--output", "npm.json",
		"--runner-input", "runner-tags=[]", "--runner-input", `build-runner-tags-linux-amd64=["build"]`)
	if !strings.Contains(string(readFixtureBytes(t, filepath.Join(dir, "npm.json"))), snapshotTag(head)) {
		t.Fatal("npm source image missing expected snapshot tag")
	}
	for _, platforms := range [][]string{{"linux/amd64"}, {"linux/amd64", "linux/arm64"}} {
		const repo = "registry.example.org/account/project"
		config := snapshotOverlays(strings.Join(platforms, ","))[".forge-ci/artifacts.yml"]
		if err = os.WriteFile(filepath.Join(dir, "images.yml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		run(binary, "container", "snapshot-images", "plan", "--file", "images.yml", "--branch", "snapshot-check",
			"--source-sha", head, "--image-repository", repo, "--publish", "--output", "images.json",
			"--runner-input", "runner-tags=[]", "--runner-input", `build-runner-tags-linux-amd64=["build"]`,
			"--runner-input", `build-runner-tags-linux-arm64=["arm"]`)
		if !sameSnapshotJSON(readFixtureBytes(t, filepath.Join(dir, "images.json")), snapshotImagePlan(repo, head, epoch, platforms)) {
			t.Fatalf("snapshot image plan does not match fixture for %v", platforms)
		}
	}
	const root = "snapshot-files/cli/"
	files := map[string][]byte{}
	for _, name := range []string{"snapshot-files.json", "linux-amd64/cli-linux-amd64", "linux-arm64/cli-linux-arm64"} {
		files[name] = readFixtureBytes(t, filepath.Join(dir, root, name))
	}
	bundle := artifactZip(t, files, root)
	if err := verifySnapshotFiles(plan, bundle, root, "snapshot-check", head, epoch); err != nil {
		t.Fatal(err)
	}
	if verifySnapshotFiles(plan, bundle, root, "snapshot-check", head, epoch+1) == nil {
		t.Fatal("accepted plan from a different commit time")
	}
	files["linux-arm64/cli-linux-arm64"][1000] ^= 1
	if verifySnapshotFiles(plan, artifactZip(t, files, root), root, "snapshot-check", head, epoch) == nil {
		t.Fatal("accepted modified executable")
	}
}
