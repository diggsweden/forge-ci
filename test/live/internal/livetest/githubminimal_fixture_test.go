// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

const minimalNodeImage = "ghcr.io/itiquette/forge-ci-runtime-node-24@sha256:e90d3dcfdbe048329e0eb23cad813b95722fcb077b2261038da34bbca91e6d91"
const minimalBotEmail = "forge-lab-minimal@hosted.invalid"

func minimalPreparationWorkflow(t *testing.T, engine, commit string) string {
	t.Helper()

	workflow := `name: Minimal version preparation
on:
  push:
    tags: ['release-request/v*']
permissions:
  contents: read
jobs:
  prepare:
    uses: ENGINE/.github/workflows/version-bump.yml@COMMIT
    permissions:
      contents: write
      actions: read
    with:
      branch: main
      runtime-image: IMAGE
      git-signing-method: ssh
      bot-name: Forge Lab Minimal
      bot-email: EMAIL
      project-type: npm
    secrets:
      RELEASE_SSH_SIGNING_KEY: ${{ secrets.RELEASE_SSH_SIGNING_KEY }}
      RELEASE_TOKEN: ${{ secrets.RELEASE_TOKEN }}
`

	return strings.NewReplacer("ENGINE", engine, "COMMIT", commit, "IMAGE", minimalNodeImage, "EMAIL", minimalBotEmail).Replace(workflow)
}

func TestMinimalPreparationWorkflow_PinsBootstrapToEngineSnapshot(t *testing.T) {
	t.Parallel()

	const engine = "fixture-owner/minimal-engine"

	commit := strings.Repeat("a", 40)

	var workflow struct {
		Jobs map[string]struct {
			Uses string            `yaml:"uses"`
			With map[string]string `yaml:"with"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(minimalPreparationWorkflow(t, engine, commit)), &workflow); err != nil {
		t.Fatal(err)
	}

	call := workflow.Jobs["prepare"]
	if call.Uses != engine+"/.github/workflows/version-bump.yml@"+commit {
		t.Fatalf("consumer must call the immutable fixture engine snapshot: %s", call.Uses)
	}

	if _, stale := call.With["forge-ci-sha"]; stale {
		t.Error("the call passes forge-ci-sha, which the GitHub layer no longer declares")
	}

	if call.With["runtime-image"] != minimalNodeImage {
		t.Error("fixture toolchain image must remain digest-pinned")
	}
}

var minimalPreparationWorkflows = []string{
	"version-bump.yml",
	"generate-changelog.yml",
	"resolve-forge-ci-bootstrap.yml",
}

func TestMinimalPreparationSnapshot_IncludesLocalWorkflowDependencies(t *testing.T) {
	t.Parallel()

	for _, name := range minimalPreparationWorkflows {
		body, err := os.ReadFile(filepath.Join(reporoot.Path(t), ".github/workflows", name))
		if err != nil {
			t.Fatal(err)
		}

		var workflow struct {
			Jobs map[string]struct {
				Uses string `yaml:"uses"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(body, &workflow); err != nil {
			t.Fatal(err)
		}

		for job, call := range workflow.Jobs {
			dependency, local := strings.CutPrefix(call.Uses, "./.github/workflows/")
			if local && !slices.Contains(minimalPreparationWorkflows, dependency) {
				t.Errorf("%s job %s calls %s, missing from the hosted snapshot", name, job, dependency)
			}
		}
	}
}
