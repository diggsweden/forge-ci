// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExternalRelease_NPMCheckpoint(t *testing.T) {
	const token = "RELEASE_REGISTRY_TOKEN"
	jobs := map[string]any{"release-checkpoint": map[string]any{}}
	for _, name := range []string{draftProducer, consumerSignerJob} {
		jobs[name] = map[string]any{"secrets": map[string]any{token: actionSecretRef(token)}}
	}
	addNPMJobs(jobs, PublishedLayer{SHA: strings.Repeat("a", 40)}, "node", []string{"one", "two"})
	for job, want := range map[string][]string{
		"check-packages":  {"prepare", "build", "release-checkpoint"},
		"publish-package": {"check-packages", "sign-and-publish"},
	} {
		spec, _ := jobs[job].(map[string]any)
		needs, _ := spec["needs"].([]string)
		if !slices.Equal(needs, want) {
			t.Fatalf("%s needs %v, want %v", job, needs, want)
		}
	}
	for name, job := range jobs {
		want := 0
		if name == "publish-package" {
			want = 2
		}
		spec, ok := job.(map[string]any)
		if !ok || strings.Count(consumerYAML(t, spec), token) != want {
			t.Fatalf("unexpected registry grant in %s", name)
		}
	}
}

func TestExternalReleaseUploadID(t *testing.T) {
	layer := PublishedLayer{WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/engine", SHA: strings.Repeat("a", 40)}
	action := "https://lab.invalid/lab/engine/.forgejo/actions/upload-dist@" + layer.SHA
	dist := map[string]any{"uses": action, "id": "dist"}
	if releaseUploadID([]any{dist}, layer) != "dist" {
		t.Fatal("canonical dist step rejected")
	}
	for name, steps := range map[string][]any{
		"wrong artifact": {map[string]any{"uses": action, "id": "dist", "with": map[string]any{"artifact-name": "other"}}},
		"missing":        {map[string]any{"run": "go build"}},
		"unnamed":        {map[string]any{"uses": action}},
		"expression":     {map[string]any{"uses": action, "id": "x.outputs.digest || steps.other"}},
		"conditional":    {map[string]any{"uses": action, "id": "dist", "if": false}},
		"ignored":        {map[string]any{"uses": action, "id": "dist", "continue-on-error": true}},
		"script":         {map[string]any{"uses": action, "id": "dist", "run": "true"}},
		"duplicate":      {dist, map[string]any{"id": "DIST", "run": "true"}},
		"multiple":       {dist, map[string]any{"uses": action, "id": "handoff"}},
		"other layer":    {map[string]any{"uses": "https://other.invalid/" + action, "id": "dist"}},
	} {
		if releaseUploadID(steps, layer) != "" {
			t.Errorf("accepted %s handoff", name)
		}
	}
}

func TestExternalReleaseBoundary(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return consumerGit(t, root, "", args...) }
	git("init", "--initial-branch=main")
	for path, body := range map[string]string{
		".forge-ci/artifacts.yml":      "artifacts: [{name: app, project-type: go}]\n",
		".github/workflows/other.yml":  "on: push\n",
		".forgejo/workflows/other.yml": "on: push\n",
		".gitlab-ci.yml":               "unreviewed: {script: exit 1}\n",
		".gitlab/check-release.sh":     "go test ./...\n",
		".gitlab/build-release.sh":     "go build ./...\n",
		".gitlab/merge-request.yml": `workflow:
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
stages: [test, build]
include:
  - component: lab.invalid/source/engine/check@pin
    inputs: {job-name: unit, job-image: $CI_JOB_IMAGE, commands: ["go test ./..."]}
  - component: lab.invalid/source/engine/nanolinter@pin
    inputs: {job-name: lint, nanolinter-image: untrusted}
  - component: lab.invalid/source/engine/build-go@pin
    inputs: {runtime-image: $CI_JOB_IMAGE}
`,
		externalCaller: `on: push
jobs:
  publish: {run: unreviewed}
  build:
    runs-on: unreviewed
    outputs: {dist-digest: unreviewed}
    steps:
      - run: go build ./...
      - id: handoff
        uses: owner/engine/.forgejo/actions/upload-dist@PIN_FORGE_CI_SHA
`,
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-m", "consumer")
	head := git("rev-parse", "HEAD")
	source := FreezeConsumer(t, root, head)
	layer := PublishedLayer{Host: "lab.invalid", OwnerRepo: "lab/engine", WebBaseURL: "https://lab.invalid", SHA: strings.Repeat("a", 40)}
	const caller = `jobs:
  build:
    runs-on: ordinary
    outputs:
      dist-digest: ${{ steps.dist.outputs.digest }}
  prepare:
    with:
      runtime-image-node: trusted-node
  sign-and-publish:
    uses: trusted
    with:
      dist-digest: ${{ needs.build.outputs.dist-digest }}
`
	fj := source.StageFileRelease(t, &ForgejoDriver{}, layer, map[string]string{externalCaller: caller}, StableFiles)
	body := fj.git(t, "show", fj.Main+":"+externalCaller)
	if strings.Contains(body, "unreviewed") || !strings.Contains(body, "go build ./...") ||
		!strings.Contains(body, "${{ steps.handoff.outputs.digest }}") || !strings.Contains(body, "${{ needs.build.outputs.dist-digest }}") ||
		!strings.Contains(body, "uses: trusted") || !strings.Contains(body, "upload-dist@"+layer.SHA) ||
		fj.git(t, "ls-tree", "-r", "--name-only", fj.Main, "--", ".github", ".forgejo") != externalCaller {
		t.Fatal("external build lost its command or supplied a privileged job")
	}
	for _, mode := range []FileReleaseMode{DraftFiles, PrereleaseFiles} {
		staged := source.StageFileRelease(t, &ForgejoDriver{}, layer, map[string]string{externalCaller: caller}, mode)
		workflow := staged.git(t, "show", staged.Main+":"+externalCaller)
		if staged.ReleaseMode != mode || (strings.Count(workflow, `release-draft: "true"`) == 1) != (mode == DraftFiles) ||
			(strings.Count(workflow, "release-policy: stable-prerelease") == 2) != (mode == PrereleaseFiles) {
			t.Fatalf("unexpected %s policy", mode)
		}
	}
	checkPackageHandoff(t, source, layer, caller)
	gl := source.StageFileRelease(t, &GitLabDriver{}, layer, map[string]string{}, StableFiles)
	if gl.git(t, "ls-tree", "-r", "--name-only", gl.Main, "--", ".github", ".forgejo") != "" ||
		gl.git(t, "show", gl.Main+":.gitlab/build-release.sh") != "go build ./..." ||
		!strings.Contains(gl.git(t, "show", gl.Main+":.gitlab-ci.yml"), "when: never") {
		t.Fatal("GitLab staging reused the Forgejo tree or enabled seed execution")
	}
	for _, staged := range []ExternalConsumer{fj, gl} {
		requireConsumerSignOff(t, staged, staged.Main)
		if staged.git(t, "rev-list", "--count", staged.Main) != "1" {
			t.Fatal("consumer history included in scratch push")
		}
	}
	linter := "registry.invalid/lint@sha256:" + strings.Repeat("b", 64)
	review := gl.ReleaseReview(t, layer, "registry.invalid/build@sha256:"+strings.Repeat("c", 64), linter)
	requireConsumerSignOff(t, review, review.Head)
	if !review.ReportsResults() || strings.Contains(review.Policy, "untrusted") ||
		strings.Count(review.Policy, "@"+layer.SHA) != 3 || !strings.Contains(review.Policy, linter) ||
		strings.Contains(review.Policy, "$CI_JOB_IMAGE") || !strings.Contains(review.Policy, "go test ./...") {
		t.Fatal("review must preserve the gate while binding the lab components and approved images")
	}
	if review.git(t, "show", "-s", "--format=%P", review.Head) != gl.Main ||
		review.git(t, "diff", "--name-only", gl.Main, review.Head) != ".forge-ci-consumer-trial" {
		t.Fatal("post-release review must be one marker on the staged release input")
	}
	requireConsumerHEAD(t, root, head)
}

func checkPackageHandoff(t *testing.T, consumer ExternalConsumer, layer PublishedLayer, caller string) {
	t.Helper()
	consumer.Packages = []string{"example"}
	// Both signers read the digest; npm also checks it before publication.
	for mode, readers := range map[FileReleaseMode]int{NPMPackages: 2, DistroPackages: 1} {
		workflow := consumer.releaseCaller(t, layer, caller, mode)
		if strings.Count(workflow, "${{ steps.handoff.outputs.digest }}") != 1 ||
			strings.Count(workflow, "${{ needs.build.outputs.dist-digest }}") != readers ||
			strings.Contains(workflow, "unreviewed") {
			t.Fatalf("%s lost the trusted digest handoff", mode)
		}
	}
}
