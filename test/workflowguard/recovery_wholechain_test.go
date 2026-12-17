// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Every shared release boundary receives the CLI through the one action,
// whose gate is the shipped script run here, admitting the pinned engine
// identity and runtime image digest on every attempt.
func TestSharedReleaseWholeChainCanonicalAdmission(t *testing.T) {
	for _, file := range []string{"release-orchestrator.yml", "release-create-github.yml", "release-images-build.yml", "release-images-sign.yml", "release-images-promote.yml"} {
		var workflow struct {
			Jobs map[string]struct {
				Steps []struct {
					Uses string         `yaml:"uses"`
					With map[string]any `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/"+file), &workflow))

		found := 0

		for job, definition := range workflow.Jobs {
			for _, step := range definition.Steps {
				if strings.HasSuffix(step.Uses, "/consume-canonical-cli") {
					found++

					require.NotEmpty(t, step.With["runtime-image"], "%s/%s passes its runtime image to the gate", file, job)
					require.NotContains(t, step.With, "canonical-delivery-json", "%s/%s must not pass removed canonical-delivery-json", file, job)
				}
			}
		}

		require.Positive(t, found, file+" must retain canonical admission")
	}

	script := filepath.Join(reporoot.Path(t), "scripts/ci/canonical-consumer.sh")

	for _, tc := range []struct {
		name, attempt, image string
		accepted             bool
	}{
		{"original", "1", "registry.invalid/runtime@sha256:" + strings.Repeat("c", 64), true},
		{"rerun attempt", "2", "registry.invalid/runtime@sha256:" + strings.Repeat("c", 64), true},
		{"zero attempt", "0", "registry.invalid/runtime@sha256:" + strings.Repeat("c", 64), false},
		{"tag runtime image", "2", "registry.invalid/runtime:latest", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sha := strings.Repeat("a", 40)
			output := filepath.Join(t.TempDir(), "env")
			env := map[string]string{
				"GITHUB_RUN_ID": "77", "GITHUB_RUN_ATTEMPT": tc.attempt, "GITHUB_SERVER_URL": "https://github.com",
				"ENGINE_REPOSITORY": "example/engine", "ENGINE_COMMIT": sha,
				"RUNTIME_IMAGE": tc.image, "GITHUB_ENV": output,
			}

			cmd := exec.CommandContext(t.Context(), testenv.GNUExecutable(t, "bash"), "-p", script, "gate")
			for key, value := range env {
				cmd.Env = append(cmd.Env, key+"="+value)
			}

			body, err := cmd.CombinedOutput()
			if tc.accepted {
				require.NoError(t, err, string(body))
				trusted, err := os.ReadFile(output)
				require.NoError(t, err)
				require.Contains(t, string(trusted), "ENGINE_ORIGIN=https://github.com/example/engine\n")
			} else {
				require.Error(t, err, string(body))
				require.NoFileExists(t, output)
			}
		})
	}
}
