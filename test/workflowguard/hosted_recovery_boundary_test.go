// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

// Run the shipped shell, not a reimplementation of canonical admission. A
// failed-job-only native rerun increments GITHUB_RUN_ATTEMPT; the gate admits
// valid attempts and engine/image identity and refuses malformed values.
func TestGitHubRecoveryCanonicalAttemptBoundary(t *testing.T) {
	t.Parallel()

	script := filepath.Join(reporoot.Path(t), "scripts/ci/canonical-consumer.sh")

	sha := strings.Repeat("a", 40)

	for _, tc := range []struct {
		name, key, value string
		accepted         bool
	}{
		{name: "original attempt", accepted: true},
		{name: "native retry attempt", key: "GITHUB_RUN_ATTEMPT", value: "2", accepted: true},
		{name: "zero attempt", key: "GITHUB_RUN_ATTEMPT", value: "0"},
		{name: "overflow attempt", key: "GITHUB_RUN_ATTEMPT", value: "18446744073709551617"},
		{name: "arithmetic injection attempt", key: "GITHUB_RUN_ATTEMPT", value: "x[$(touch unexpected)]"},
		{name: "invalid run id", key: "GITHUB_RUN_ID", value: "0"},
		{name: "short engine commit", key: "ENGINE_COMMIT", value: "deadbeef"},
		{name: "invalid engine repository", key: "ENGINE_REPOSITORY", value: "unowned"},
		{name: "tag runtime image", key: "RUNTIME_IMAGE", value: "registry.invalid/runtime:latest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outputFile := filepath.Join(t.TempDir(), "env")

			env := map[string]string{
				"GITHUB_RUN_ID": "77", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_SERVER_URL": "https://github.com",
				"ENGINE_REPOSITORY": "example/engine", "ENGINE_COMMIT": sha,
				"RUNTIME_IMAGE": "registry.invalid/runtime@sha256:" + strings.Repeat("c", 64), "GITHUB_ENV": outputFile,
			}
			if tc.key != "" {
				env[tc.key] = tc.value
			}

			cmd := exec.CommandContext(t.Context(), testenv.GNUExecutable(t, "bash"), "-p", script, "gate")
			for key, value := range env {
				cmd.Env = append(cmd.Env, key+"="+value)
			}

			body, err := cmd.CombinedOutput()
			if tc.accepted {
				require.NoError(t, err, string(body))

				published, readErr := os.ReadFile(outputFile)
				require.NoError(t, readErr)
				require.Contains(t, string(published), "ENGINE_ORIGIN=https://github.com/example/engine\n")
			} else {
				require.Error(t, err, string(body))

				_, statErr := os.Stat(outputFile)
				require.ErrorIs(t, statErr, os.ErrNotExist, "refusal must not export trusted identity")
			}
		})
	}
}

// The command recorder represents a failed checkpoint validator. This proves
// shell failure propagation and ordering, not cryptographic provenance checks.
func TestGitHubMismatchedCheckpointStopsBeforeAuthority(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ file, job, checkpoint, mutation string }{
		{"release-images-sign.yml", "sign", "Verify checkpoint before signing authority is used", "container release-images sign"},
		{"release-images-promote.yml", "promote", "Verify exact signer checkpoint", "container release-images promote"},
	} {
		t.Run(tc.job, func(t *testing.T) {
			t.Parallel()

			var workflow struct {
				Jobs map[string]struct {
					Steps []struct {
						Name     string `yaml:"name"`
						Run      string `yaml:"run"`
						Continue any    `yaml:"continue-on-error"`
					} `yaml:"steps"`
				} `yaml:"jobs"`
			}
			require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/"+tc.file), &workflow))

			var checkpoint, mutation string
			for _, step := range workflow.Jobs[tc.job].Steps {
				if step.Name == tc.checkpoint {
					checkpoint = step.Run
					require.Nil(t, step.Continue)
				}

				if strings.Contains(step.Run, tc.mutation) {
					require.NotEmpty(t, checkpoint)

					mutation = step.Run
				}
			}

			require.NotEmpty(t, mutation)
			root := t.TempDir()
			log := filepath.Join(root, "calls")
			mockbinary.WriteExecutable(t, filepath.Join(root, "forge-ci"), []byte("#!/bin/bash\nprintf '%s\\n' \"$*\" >>\"$CALL_LOG\"\nif [[ $1 == validate && $2 == dist ]]; then exit 42; fi\n"))
			cmd := exec.CommandContext(t.Context(), "/bin/bash", "--noprofile", "--norc", "-euo", "pipefail", "-c", checkpoint+"\n"+mutation)
			cmd.Env = []string{"PATH=" + root + ":/usr/bin:/bin", "CALL_LOG=" + log, "ARTIFACT=owned-checkpoint", "DIGEST=sha256:" + strings.Repeat("b", 64)}
			body, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, string(body))
			require.Equal(t, 42, exit.ExitCode())

			calls, err := os.ReadFile(log)
			require.NoError(t, err)
			require.Equal(t, []string{
				"artifact download --name owned-checkpoint --dir downloaded-checkpoint",
				"validate dist --dist-dir downloaded-checkpoint --manifest-root . --expected-digest sha256:" + strings.Repeat("b", 64) + " --stage-dir evidence",
			}, strings.Split(strings.TrimSpace(string(calls)), "\n"))
		})
	}
}
