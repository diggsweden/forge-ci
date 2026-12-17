// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A scratch engine must not export layers into a package owned by a different
// repository's token. Import and export must agree, and verification stays
// read-only with no registry cache on pull requests.
func TestSelfRuntimeCache_IsRepositoryScoped(t *testing.T) {
	t.Parallel()

	var workflow struct {
		Jobs map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/self-runtime-container.yml"), &workflow))

	job, ok := workflow.Jobs["build"]
	require.True(t, ok, "single build job must exist")
	require.NotContains(t, workflow.Jobs, "verify", "verify must stay collapsed into build (1x build)")
	require.NotContains(t, workflow.Jobs, "publish-arch", "publish-arch must stay collapsed into build (1x build)")

	caches, logins := 0, 0

	for _, step := range job.Steps {
		if cache, ok := step.Env["BUILD_CACHE_REPO"]; ok {
			caches++

			require.Contains(t, []string{
				"${{ github.event_name != 'pull_request' && needs.image-coordinates.outputs.build-cache-repo || '' }}",
				"${{ needs.image-coordinates.outputs.build-cache-repo }}",
			}, cache)
		}

		if password, ok := step.Env["REGISTRY_PASSWORD"]; ok {
			logins++

			require.Equal(t, "${{ secrets.GITHUB_TOKEN }}", password)
		}
	}

	require.Equal(t, 2, caches, "build has publish-mode and verify-only-mode cache bindings")
	require.Equal(t, 1, logins, "build")

	// A fresh installation has no remote cache dependency. Only an explicit
	// administrator-selected repository is passed to anonymous admission.
	body := string(reporoot.ReadFile(t, ".github/workflows/self-runtime-container.yml"))
	require.Contains(t, body, `REQUESTED_CACHE_REPO: ${{ vars.FORGE_CI_RUNTIME_BUILD_CACHE_REPO }}`)
	require.Contains(t, body, `printf 'build-cache-repo=%s\n' "$REQUESTED_CACHE_REPO"`)
	require.NotContains(t, body, `build-cache-repo=ghcr.io/`)
	require.Equal(t, "read", workflow.Jobs["build"].Permissions["packages"])
}
