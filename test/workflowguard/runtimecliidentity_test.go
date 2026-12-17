// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

func TestRuntimeImages_UseCanonicalDeliveryArtifacts(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/self-runtime-container.yml"), &workflow))

	for _, job := range []string{"plan", "build"} {
		downloads, stageChecks, bakedChecks := 0, 0, 0

		for _, step := range workflow.Jobs[job].Steps {
			if strings.HasPrefix(step.Uses, "actions/download-artifact@") && step.With["name"] == "engine-cli" {
				downloads++
			}

			if strings.Contains(step.Run, "engine-binary.sh stage") {
				require.Contains(t, step.Run, "engine-cli cli-prebuilt/forge-ci", job)
				require.NotContains(t, step.Run, "install -m0755 engine-cli", job)
				require.NotContains(t, step.Run, "tar -x", job)

				stageChecks++
			}

			if strings.Contains(step.Run, "bash scripts/ci/engine-binary.sh verify") {
				require.Contains(t, step.Run, `cat /usr/local/bin/forge-ci`, job)

				bakedChecks++
			}
		}

		require.Equal(t, 1, downloads, job)
		require.Equal(t, 1, stageChecks, job)

		if job != "plan" {
			require.Equal(t, 2, bakedChecks, "SDK qualification must verify actual baked bytes in both publish and verify-only modes: "+job)
		}
	}

	build := string(reporoot.ReadFile(t, ".github/workflows/build-cli.yml"))
	require.Contains(t, build, `bash scripts/ci/engine-binary.sh build "$arch"`)
	require.Contains(t, build, `bash scripts/ci/engine-binary.sh verify "$arch"`)
	require.Contains(t, build, "name: engine-cli")
	require.Contains(t, build, "path: engine-cli/")
}

func TestRuntimeEngineOnlyHasNoSigningAuthority(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Jobs map[string]struct {
			If          string            `yaml:"if"`
			Permissions map[string]string `yaml:"permissions"`
			Outputs     map[string]string `yaml:"outputs"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/build-cli.yml"), &workflow))
	engine := workflow.Jobs["engine"]
	require.Equal(t, map[string]string{"contents": "read"}, engine.Permissions)
	require.Equal(t, "${{ steps.engine-cli.outputs.artifact-id }}", engine.Outputs["engine-cli-artifact-id"])

	for name, job := range workflow.Jobs {
		if job.Permissions["id-token"] == "write" {
			require.Equal(t, "${{ !inputs.engine-only }}", job.If, name)
		}
	}
}

func TestRuntimeNativeSubsets_DriveVerificationBuildsAndMerge(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Env  map[string]string `yaml:"env"`
		Jobs map[string]struct {
			Steps []struct {
				Env map[string]string `yaml:"env"`
				Run string            `yaml:"run"`
			} `yaml:"steps"`
			Needs    []string `yaml:"needs"`
			If       string   `yaml:"if"`
			Runner   string   `yaml:"runs-on"`
			Strategy struct {
				Matrix string `yaml:"matrix"`
			} `yaml:"strategy"`
		} `yaml:"jobs"`
	}

	body := reporoot.ReadFile(t, ".github/workflows/self-runtime-container.yml")
	require.NoError(t, yaml.Unmarshal(body, &workflow))

	require.Equal(t, "linux/amd64,linux/arm64", workflow.Env["RUNTIME_PLATFORMS"])

	for _, job := range []string{"plan", "promote-release"} {
		found := false

		for _, step := range workflow.Jobs[job].Steps {
			if strings.Contains(step.Run, "container runtime-images "+job) {
				require.Equal(t, "${{ vars.RELEASE_PLATFORMS }}", step.Env["RELEASE_PLATFORMS"], job)
				require.Contains(t, step.Run, `--platforms "${RELEASE_PLATFORMS:-$RUNTIME_PLATFORMS}"`, job)

				found = true
			}
		}

		require.True(t, found, job)
	}

	buildJob := workflow.Jobs["build"]
	require.Contains(t, buildJob.Needs, "plan")
	require.Equal(t, "${{ fromJSON(needs.plan.outputs.arch-matrix) }}", buildJob.Strategy.Matrix)
	require.Equal(t, "${{ matrix.arch == 'arm64' && 'ubuntu-26.04-arm' || 'ubuntu-26.04' }}", buildJob.Runner)

	require.Contains(t, workflow.Jobs["publish"].Needs, "plan")
	require.Equal(t, "${{ fromJSON(needs.plan.outputs.image-matrix) }}", workflow.Jobs["publish"].Strategy.Matrix)

	require.Empty(t, workflow.Jobs["plan"].If, "verification also needs a plan on PR and verify-only dispatch")
	require.Contains(t, string(body), "container release-images plan --runtime-roster")
	require.Contains(t, string(body), "BUILD_PLATFORM: linux/${{ matrix.arch }}")
	require.Contains(t, string(body), "engine-binary.sh verify \"$RUNTIME_ARCH\"")
	require.NotContains(t, string(body), "matrix.runtime")
	require.NotContains(t, string(body), "matrix.platform")
	require.Contains(t, string(body), "RUNTIME_TARGET: ${{ matrix.target }}")
	require.Contains(t, string(body), `.plan.builds[].arch`)
	require.Contains(t, string(body), `--layout-source "$arch=layouts-$arch/$RUNTIME_TARGET"`)
	require.Contains(t, string(body), `container runtime-images validate-smoke`)
	require.Contains(t, string(body), `container runtime-images promote-release`)
	require.NotContains(t, string(body), "--pattern")
}
