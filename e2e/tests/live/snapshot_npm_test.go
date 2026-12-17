// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

const (
	npmSnapshotFixture = "hello-npm-package"
	npmSnapshotTarball = "example-org-hello-npm-package-0.1.0.tgz"
	npmSnapshotRoot    = "snapshot-files/hello-npm-package/"
)

// TestSnapshot_NPMFiles dispatches main but builds development. Only the
// selected commit exports the extra symbol in the downloaded workspace.
func TestSnapshot_NPMFiles(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			image := pinnedImage(t, "NPM_IMAGE")
			layer := publishedLayerFor(t, session, driver)
			pairs := consumerPairs()
			if _, ok := driver.(*live.GitLabDriver); ok {
				pairs = []consumerPair{{"public-sha1", live.RepoOpts{ObjectFormat: "sha1"}}}
			}
			pairs = append(pairs, consumerPair{"private-sha1", live.RepoOpts{Private: true, ObjectFormat: "sha1"}})
			for _, pair := range pairs {
				t.Run(liveCase(t, pair.name), func(t *testing.T) {
					repo := live.NewScratchRepo(workContext(t), t, driver, "npm-files", pair.opts)
					switch d := driver.(type) {
					case *live.ForgejoDriver:
						forgejoNPMFiles(t, d, repo, layer, image)
					case *live.GitLabDriver:
						gitlabNPMFiles(t, d, repo, layer, image)
					default:
						t.Fatal("expected a lab snapshot driver")
					}
				})
			}
		})
	}
}

func npmDevelopmentSource(t *testing.T, root string) []byte {
	t.Helper()
	source := readFixtureBytes(t, filepath.Join(root, "src/index.js"))

	return append(source, []byte("\nexport const branch = 'development';\n")...)
}

func pushNPMBranches(t *testing.T, d live.ForgeDriver, repo live.Repo, overlays map[string]string) (string, string) {
	t.Helper()
	ctx := workContext(t)
	root := fixturePath(t, npmSnapshotFixture)
	main, err := d.PushTree(ctx, repo, root, live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "main", Overlays: overlays,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	git("switch", "-c", "development", main)
	if err = os.WriteFile(filepath.Join(dir, "src/index.js"), npmDevelopmentSource(t, root), 0o600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-am", "feat: identify the development package")
	head := git("rev-parse", "HEAD")
	git("push", "origin", "development")

	return main, head
}

func forgejoNPMFiles(t *testing.T, d *live.ForgejoDriver, repo live.Repo, layer live.PublishedLayer, image string) {
	t.Helper()
	ctx := workContext(t)
	before, err := d.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.SetActions(ctx, repo, false); err != nil {
		t.Fatal(err)
	}
	workflow := fmt.Sprintf(`name: npm file snapshot
on:
  workflow_dispatch:
jobs:
  snapshot:
    uses: %[1]s/.forgejo/workflows/snapshot-images.yml@%[2]s
    with:
      forge-ci-repository: %[1]s
      forge-ci-sha: %[2]s
      runs-on: ${{ vars.CI_RUNNER_LABEL }}
      branch: development
      artifacts-config: .forge-ci/service-development.yml
      publish-containers: false
      publish-files: true
      runtime-image-node: %[3]s
`, layer.OwnerRepo, layer.SHA, image)
	main, head := pushNPMBranches(t, d, repo, map[string]string{".forgejo/workflows/development.yml": workflow})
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
	run, err := d.DispatchDevelopment(ctx, repo, main, "development", head)
	if err != nil || !run.Succeeded() {
		t.Fatalf("development dispatch %s: %s: %v; %s", run.WebURL, run.Status, err, run.FailureMarkers())
	}
	if err = d.VerifyOnlyRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyNoReleaseAuthority(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, refs); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyOwnerInventory(ctx, before); err != nil {
		t.Fatal(err)
	}
	bundle := "snapshot-images-files-hello-npm-package-0.0.0-snapshot-development-" + head[:7]
	ids, err := d.RunArtifacts(ctx, run, "snapshot-images-plan", "snapshot-images", bundle)
	if err != nil {
		t.Fatal(err)
	}
	out := forgejoSnapshotArtifacts(t, d, run, ids, head)
	out.Bundle, err = d.ArtifactZip(ctx, repo, ids[bundle], 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyNPMFiles(t, out, "", head); err != nil {
		t.Fatal(err)
	}
}

func gitlabNPMFiles(t *testing.T, d *live.GitLabDriver, repo live.Repo, layer live.PublishedLayer, image string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 25*time.Minute)
	defer cancel()
	policy := fmt.Sprintf(`include:
  - component: %[1]s/%[2]s/snapshot-images@%[3]s
    inputs:
      forge-ci-repository: %[2]s
      server-url: %[4]s
      registry: %[5]s
      runner-tags: %[6]s
      build-runner-tags-linux-amd64: %[6]s
      build-runner-tags-linux-arm64: []
      job-image: %[7]s
      build-image: %[7]s
      runtime-image-node: %[8]s
      branch: development
      artifacts-config: .forge-ci/service-development.yml
      publish-containers: false
      publish-files: true
    rules:
      - if: '$CI_PIPELINE_SOURCE == "api" && $CI_COMMIT_BRANCH == "main"'
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.WebBaseURL, registryHost(t, d), labelsJSON(layer.RunnerTags), pinnedImage(t, "GO_IMAGE"), image)
	main, head := pushNPMBranches(t, d, repo, nil)
	refs := map[string]string{"main": main, "development": head}
	if err := d.VerifyDevelopmentRefs(ctx, repo, refs); err != nil {
		t.Fatal(err)
	}
	pin := pinSnapshotPolicy(ctx, t, d, repo, policy)
	run, err := d.RequestSnapshot(ctx, repo, main, "", "")
	if err != nil || !run.Succeeded() {
		t.Fatalf("snapshot policy %s pipeline %s: %s: %v", pin, run.WebURL, run.Status, err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, refs); err != nil {
		t.Fatal(err)
	}
	out, err := d.Snapshot(ctx, repo, run, head, "Snapshot: files hello-npm-package")
	if err != nil {
		t.Fatal(err)
	}
	if want := "hello-npm-package-0.0.0-snapshot-development-" + head[:7] + ".zip"; out.BundleFilename != want {
		t.Fatalf("file job archive %q, want %q", out.BundleFilename, want)
	}
	if err = verifyNPMFiles(t, out, npmSnapshotRoot, head); err != nil {
		t.Fatal(err)
	}
}

func verifyNPMFiles(t *testing.T, out live.SnapshotArtifacts, root, head string) error {
	t.Helper()
	plan := fmt.Sprintf(`{
		"version":1,"enabled":false,"source_sha":%q,"source_branch":"development",
		"base_version":"0.0.0","source_date_epoch":"%d","tag":%q,
		"artifacts":[],"builds":[],"images":[],
		"files":[{"name":"hello-npm-package","project_type":"npm","working_directory":".",
			"publish_to":["forge-packages"],"sboms":"all","effective_sboms":["build","analyzed-artifact","analyzed-container"],
			"build_artifact_name":"hello-npm-package-build-artifacts","build_sbom_artifact_name":"hello-npm-package-build-sbom",
			"npm":{"node_version":"26","tag":"release-{version}"}}]
	}`, head, out.Epoch, branchSnapshotTag("development", head))
	if !sameSnapshotJSON(out.Plan, plan) || !sameSnapshotJSON(out.Receipts, "[]") {
		return fmt.Errorf("expected only the npm workspace at development@%s: %w", head, live.ErrVerification)
	}
	files, err := live.ReadArtifactZip(out.Bundle, "", map[string]int64{
		root + "snapshot-files.json": 16 << 10, root + npmSnapshotTarball: 1 << 20,
	}, 2<<20)
	if err != nil {
		return err
	}
	packed := files[root+npmSnapshotTarball]
	receipt := fmt.Sprintf(`{"version":1,"source_sha":%q,"source_branch":"development",
		"snapshot_version":"0.0.0-snapshot-development-%s","name":"hello-npm-package","project_type":"npm",
		"signing":"NONE","files":[{"path":%q,"sha256":"%x","size":%d,"mode":"0644"}]}`,
		head, head[:7], npmSnapshotTarball, sha256.Sum256(packed), len(packed))
	if !sameSnapshotJSON(files[root+"snapshot-files.json"], receipt) {
		return fmt.Errorf("unsigned npm receipt differs from source or delivered tarball: %w", live.ErrVerification)
	}

	return verifyNPMWorkspace(t, packed)
}

func verifyNPMWorkspace(t *testing.T, packed []byte) error {
	t.Helper()
	stream, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	root := fixturePath(t, npmSnapshotFixture)
	const member = "package/node_modules/@example-org/greeting/"
	if err = verifyScratchFiles(stream, map[string][]byte{
		"package/package.json":  readFixtureBytes(t, filepath.Join(root, "package.json")),
		"package/src/index.js":  npmDevelopmentSource(t, root),
		member + "package.json": readFixtureBytes(t, filepath.Join(root, "packages/greeting/package.json")),
		member + "src/index.js": readFixtureBytes(t, filepath.Join(root, "packages/greeting/src/index.js")),
	}); err != nil {
		return fmt.Errorf("development workspace contents: %w", err)
	}
	tail, err := io.ReadAll(io.LimitReader(stream, 65537))
	if err != nil || len(tail) > 65536 || len(bytes.Trim(tail, "\x00")) != 0 {
		return live.ErrVerification
	}

	return nil
}
