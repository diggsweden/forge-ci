// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestWorkflowGuard_CanonicalBuilderProfileGraph(t *testing.T) {
	t.Parallel()
	root := readCanonicalConsumerWorkflow(t, "release-orchestrator.yml")
	call := root.Jobs["canonical-cli"]
	require.Equal(t, "${{ inputs['canonical-builder-image'] }}", call.With["runtime-image"], "never fall back to a possibly Rust-only product runtime")
	require.Equal(t, "${{ inputs['runtime-image'] }}", call.With["receive-runtime-image"])
	require.Equal(t, "${{ inputs['forge-ci-source'] == 'build' }}", call.If, "canonical CLI builds only when forge-ci-source=build")
	require.NotContains(t, call.With, "engine-commit", "the bootstrap resolves the engine that serves it")
	require.NotContains(t, call.With, "engine-repository", "the bootstrap resolves the engine that serves it")
	require.NotContains(t, root.Jobs["validate-prerequisites"].With["runtime-image"], "canonical-builder-image")

	var workflow struct {
		Jobs map[string]struct {
			Uses      string `yaml:"uses"`
			Needs     any    `yaml:"needs"`
			Container struct {
				Image string `yaml:"image"`
			} `yaml:"container"`
			Env map[string]string `yaml:"env"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/canonical-cli-bootstrap.yml"), &workflow))

	for name, image := range map[string]string{
		"canonical-build":   "${{ inputs.runtime-image }}",
		"canonical-receive": "${{ inputs.receive-runtime-image || inputs.runtime-image }}",
	} {
		job := workflow.Jobs[name]
		require.Equal(t, image, job.Container.Image)
		require.Equal(t, image, job.Env["RUNTIME_IMAGE"], "admitted helper profile must match its actual container, not the other job")
	}

	require.Equal(t, "./.github/workflows/resolve-forge-ci-bootstrap.yml", workflow.Jobs["resolve-bootstrap"].Uses)
	require.Equal(t, "resolve-bootstrap", workflow.Jobs["canonical-build"].Needs)
	require.Equal(t, []any{"resolve-bootstrap", "canonical-build"}, workflow.Jobs["canonical-receive"].Needs)
}

// The bootstrap's images are admitted by the resolver before either
// container starts: run the resolver's admission on the bootstrap's own
// images lines.
func TestCanonicalBuilderAdmission_BeforeExecution(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Jobs map[string]struct {
			With  map[string]string       `yaml:"with"`
			Steps []canonicalConsumerStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/canonical-cli-bootstrap.yml"), &workflow))
	images := workflow.Jobs["resolve-bootstrap"].With["images"]
	require.Equal(t, "runtime-image=${{ inputs['runtime-image'] }}\nreceive-runtime-image?=${{ inputs['receive-runtime-image'] }}\n", images)

	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/resolve-forge-ci-bootstrap.yml"), &workflow))

	var admit canonicalConsumerStep

	for _, step := range workflow.Jobs["resolve"].Steps {
		if step.ID == "admit" {
			admit = step
		}
	}

	require.NotEmpty(t, admit.Run)

	goImage := "registry.invalid/go@sha256:" + strings.Repeat("a", 64)
	rustImage := "registry.invalid/rust@sha256:" + strings.Repeat("b", 64)

	for _, scenario := range []struct {
		name, builder, receiver string
		valid                   bool
	}{
		{name: "root-go", builder: goImage, receiver: goImage, valid: true},
		{name: "cargo-separate-go-builder", builder: goImage, receiver: rustImage, valid: true},
		{name: "direct-go-qualified-default", builder: goImage, valid: true},
		{name: "empty-builder", receiver: rustImage},
		{name: "tag-builder", builder: "registry.invalid/go:latest", receiver: rustImage},
		{name: "short-digest-builder", builder: "registry.invalid/go@sha256:abc", receiver: rustImage},
		{name: "conflicting-builder-selections", builder: goImage + " " + rustImage, receiver: rustImage},
		{name: "shell-builder", builder: "$(touch forbidden)", receiver: rustImage},
		{name: "tag-receiver", builder: goImage, receiver: "registry.invalid/rust:latest"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			// A missing input reaches the resolver as an empty reference.
			lines := strings.NewReplacer("${{ inputs['runtime-image'] }}", scenario.builder, "${{ inputs['receive-runtime-image'] }}", scenario.receiver).Replace(images)
			cmd := exec.CommandContext(t.Context(), testBash(t), "-c", "(\n"+admit.Run+"\n) && printf private > effect\n")
			cmd.Dir = dir
			cmd.Env = []string{"IMAGES=" + lines, "CONTAINER_USER=1001:0"}

			out, err := cmd.CombinedOutput()
			if scenario.valid {
				require.NoError(t, err, string(out))
				require.FileExists(t, filepath.Join(dir, "effect"))
			} else {
				require.Error(t, err)
				require.NoFileExists(t, filepath.Join(dir, "effect"))
			}

			require.NoFileExists(t, filepath.Join(dir, "forbidden"))
		})
	}
}
