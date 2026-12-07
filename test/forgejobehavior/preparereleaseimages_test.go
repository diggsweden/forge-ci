// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// planEngine logs the argv and the env the plan verb reads beside it.
const planEngine = `#!/usr/bin/env bash
set -euo pipefail
printf '%s\0' "$@" >"${FAKE_ARGV_LOG:?}"
printf '%s\n' "IMAGE_REPOSITORY=${IMAGE_REPOSITORY-unset}" "REGISTRY_USER=${REGISTRY_USER-unset}" "IMAGE_PLAN_JSON=${IMAGE_PLAN_JSON-unset}" >"${FAKE_ARGV_LOG}.env"
`

// prepare-release.yml plans the release images from release-images-with, the
// release-images.yml call's values as JSON. The step alone parses it: a value
// that is no JSON object, a key that is no input of that plan, or a value
// that is not a string would plan something else than the release builds, so
// it stops the release before the engine runs. runs-on is required, as
// release-images.yml requires it.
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

	// An expression that parses the input fails the job before the step
	// runs, so malformed JSON would never reach the step's refusal.
	for name, value := range steps[index].Env {
		if name != "RELEASE_IMAGES_WITH" && strings.Contains(value, "release-images-with") {
			t.Errorf("env %s = %q reads release-images-with; only the step parses it", name, value)
		}
	}

	script := steps[index].Run

	for name, test := range map[string]struct {
		with, refusal string
		argv, env     []string
		planned       bool
	}{
		"none": {with: "", planned: false},
		"allowed keys": {
			with:    `{"artifacts-config":".forge-ci/images.yml","image-repository":"ghcr.io/o/app","registry-username":"o","runs-on":"[\"ci\"]","build-runs-on-linux-amd64":"[\"ci\"]"}`,
			planned: true,
			argv:    []string{"--file", ".forge-ci/images.yml", "runs-on=[\"ci\"]", "build-runs-on-linux-amd64=[\"ci\"]"},
			env:     []string{"IMAGE_REPOSITORY=ghcr.io/o/app", "REGISTRY_USER=o", "IMAGE_PLAN_JSON="},
		},
		"registry user from the variable": {
			with:    `{"runs-on":"[\"ci\"]","registry-username":""}`,
			planned: true,
			env:     []string{"REGISTRY_USER=variable-user"},
		},
		"misspelt key":    {with: `{"artifact-config":".forge-ci/images.yml"}`, refusal: "names artifact-config"},
		"not a string":    {with: `{"build-runs-on-linux-amd64":["ci"]}`, refusal: "must be a string"},
		"not an object":   {with: `["artifacts-config"]`, refusal: "must be a JSON object"},
		"not JSON at all": {with: `artifacts-config: x`, refusal: "must be a JSON object"},
		"no runs-on":      {with: `{"artifacts-config":".forge-ci/images.yml"}`, refusal: "must name runs-on"},
		"empty runs-on":   {with: `{"runs-on":""}`, refusal: "must name runs-on"},
		"truncated JSON":  {with: `{"runs-on": "[\"ci\"]"`, refusal: "must be a JSON object"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "prepare-release")
			box.write(".forge-ci-helpers/.engine/bin/lib-forge-ci.sh", fakeResolver, 0o600)
			box.write(".forge-ci-helpers/.engine/bin/forge-ci", planEngine, 0o700)

			got := box.run(script,
				"RELEASE_IMAGES_WITH="+test.with,
				"RELEASE_REGISTRY_USER=variable-user",
				"RELEASE_REQUEST=release-request/v1.2.3")

			switch {
			case test.refusal != "":
				if got.status == 0 || box.argv() != nil || !strings.Contains(got.stderr, test.refusal) {
					t.Fatalf("status %d argv %q stderr %q, want a refusal naming %q before the engine", got.status, box.argv(), got.stderr, test.refusal)
				}
			case test.planned:
				argv := box.argv()
				if got.status != 0 || !slices.Contains(argv, "plan") {
					t.Fatalf("status %d argv %q stderr %q, want the images planned", got.status, argv, got.stderr)
				}

				for _, want := range test.argv {
					if !slices.Contains(argv, want) {
						t.Errorf("argv %q lacks %q", argv, want)
					}
				}

				logged, err := os.ReadFile(filepath.Join(box.root, "argv.env"))
				if err != nil {
					t.Fatal(err)
				}

				for _, want := range test.env {
					if !slices.Contains(strings.Split(string(logged), "\n"), want) {
						t.Errorf("engine env %q lacks %q", logged, want)
					}
				}
			default:
				if got.status != 0 || box.argv() != nil {
					t.Fatalf("status %d argv %q, want no plan", got.status, box.argv())
				}
			}
		})
	}
}
