// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// prepare-release.yml plans the release images from release-images-with, the
// release-images.yml call's values as JSON. A key that is no input of that
// plan, or a value that is not a string, would plan something else than the
// release builds, so it stops the release before the engine runs.
func TestPrepareRelease_ReleaseImagesWithFailsClosed(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}

	var document struct {
		Jobs map[string]struct {
			Steps []step `yaml:"steps"`
		} `yaml:"jobs"`
	}
	loadYAML(t, ".forgejo/workflows/prepare-release.yml", &document)

	steps := document.Jobs["plan"].Steps

	index := slices.IndexFunc(steps, func(s step) bool { return s.Name == "Plan the release images" })
	if index < 0 {
		t.Fatal("the plan job has no release image plan step")
	}

	script := steps[index].Run

	for name, test := range map[string]struct {
		with, refusal string
		planned       bool
	}{
		"none":            {with: "", planned: false},
		"allowed keys":    {with: `{"artifacts-config":".forge-ci/images.yml","build-runs-on-linux-amd64":"[\"ci\"]"}`, planned: true},
		"misspelt key":    {with: `{"artifact-config":".forge-ci/images.yml"}`, refusal: "names artifact-config"},
		"not a string":    {with: `{"build-runs-on-linux-amd64":["ci"]}`, refusal: "must be a string"},
		"not an object":   {with: `["artifacts-config"]`, refusal: "must be a JSON object"},
		"not JSON at all": {with: `artifacts-config: x`, refusal: "must be a JSON object"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "prepare-release")
			box.write(".forge-ci-helpers/.engine/bin/lib-forge-ci.sh", fakeResolver, 0o600)
			box.write(".forge-ci-helpers/.engine/bin/forge-ci", fakeEngine, 0o700)

			// The step's env sets every name, empty when the JSON leaves it out.
			names := []string{"DECLARATION_FILE", "IMAGE_REPOSITORY", "REGISTRY_USER", "RELEASE_PLATFORMS", "IMAGE_PLAN_JSON", "IMAGE_LABELS", "RUNS_ON", "BUILD_RUNS_ON_LINUX_AMD64", "BUILD_RUNS_ON_LINUX_ARM64"}

			env := make([]string, 0, 2+len(names))
			env = append(env, "RELEASE_IMAGES_WITH="+test.with, "RELEASE_REQUEST=release-request/v1.2.3")

			for _, name := range names {
				env = append(env, name+"=")
			}

			got := box.run(script, env...)

			switch {
			case test.refusal != "":
				if got.status == 0 || box.argv() != nil || !strings.Contains(got.stderr, test.refusal) {
					t.Fatalf("status %d argv %q stderr %q, want a refusal naming %q before the engine", got.status, box.argv(), got.stderr, test.refusal)
				}
			case test.planned:
				if got.status != 0 || !slices.Contains(box.argv(), "plan") {
					t.Fatalf("status %d argv %q stderr %q, want the images planned", got.status, box.argv(), got.stderr)
				}
			default:
				if got.status != 0 || box.argv() != nil {
					t.Fatalf("status %d argv %q, want no plan", got.status, box.argv())
				}
			}
		})
	}
}
