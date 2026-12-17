// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/testutil/ghaenv"
	"github.com/stretchr/testify/require"
)

func runtimePlanArgs(t *testing.T, ref string) []string {
	t.Helper()

	const sha = "0123456789012345678901234567890123456789"

	roster := filepath.Join(t.TempDir(), "images.json")
	require.NoError(t, os.WriteFile(roster, []byte(`[{"target":"go","name":"runtime-go","archs":["amd64","arm64"]}]`), 0o600))

	return []string{"plan", "--roster", roster, "--platforms", "linux/arm64", "--image-namespace", "registry.example/acme",
		"--source-sha", sha, "--checked-out-sha", sha, "--run-id", "123-1", "--publication-ref", ref, "--publication-branch", "main"}
}

func TestRuntimePlanReleaseRequestProjectsAdmittedMatrix(t *testing.T) {
	const ref = "refs/tags/release-request/v1.2.3"

	for _, policy := range []string{"github", "gitlab"} {
		t.Run(policy, func(t *testing.T) {
			env := ghaenv.Setup(t)
			output := filepath.Join(t.TempDir(), "plan.json")
			args := append(runtimePlanArgs(t, ref), "--alias-policy", policy, "--output", output)
			require.NoError(t, runtimeImagesPlanCmd().Run(t.Context(), args))

			body, err := os.ReadFile(output)
			require.NoError(t, err)

			var plan pipeline.RuntimeImagesPlan
			require.NoError(t, json.Unmarshal(body, &plan))
			require.Equal(t, ref, plan.Runtime.Ref)
			require.Equal(t, policy, plan.Runtime.AliasPolicy)
			require.Equal(t, plan.Publications[0].Plan.Images[0].CandidateTag, env.Output("candidate-tag"))
			require.JSONEq(t, `{"include":[{"target":"go","arch":"arm64"}]}`, env.Output("build-matrix"))
		})
	}
}

func TestRuntimePlanRefusalsPreserveOutputs(t *testing.T) {
	const (
		branch  = "refs/heads/main"
		request = "refs/tags/release-request/v1.2.3"
	)

	t.Run("write only without output", func(t *testing.T) {
		env := ghaenv.Setup(t)
		args := append(runtimePlanArgs(t, branch), "--write-only")
		require.ErrorContains(t, runtimeImagesPlanCmd().Run(t.Context(), args), "--output")
		require.Empty(t, env.Output("build-matrix"))
	})

	for _, tc := range []struct {
		name, ref string
		flags     []string
	}{
		{"default request", request, nil},
		{"default write only", request, []string{"--write-only"}},
		{"default weekly", branch, []string{"--weekly"}},
		{"unknown target", branch, []string{"--target", "missing"}},
		{"unselected arch", branch, []string{"--target", "go", "--arch", "amd64"}},
		{"arch without target", branch, []string{"--arch", "arm64"}},
		{"ignored target", branch, []string{"--write-only", "--target", "go"}},
		{"conflicting platforms", branch, []string{"--platform-matrix", `[{"platform":"linux/amd64","suffix":"amd64"}]`}},
		{"invalid request aliases", request, []string{"--alias-policy", "github", "--weekly"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := ghaenv.Setup(t)
			output := filepath.Join(t.TempDir(), "plan.json")
			require.NoError(t, os.WriteFile(output, []byte("previous"), 0o600))
			args := append(runtimePlanArgs(t, tc.ref), "--output", output)
			require.Error(t, runtimeImagesPlanCmd().Run(t.Context(), append(args, tc.flags...)))

			body, err := os.ReadFile(output)
			require.NoError(t, err)
			require.Equal(t, "previous", string(body))

			matrix, err := os.ReadFile(env.OutputPath)
			require.NoError(t, err)
			require.Empty(t, matrix)
		})
	}
}

func TestRuntimeMatrixCommand_WritesSelectedNativeMatricesWithoutPublicationAuthority(t *testing.T) {
	root := t.TempDir()
	roster, output := filepath.Join(root, "images.json"), ghaenv.Setup(t).OutputPath
	require.NoError(t, os.WriteFile(roster, []byte(`[{"target":"go","name":"runtime-go","archs":["amd64","arm64"]},{"target":"android","name":"runtime-android","archs":["amd64"]}]`), 0600))

	t.Setenv("GITHUB_REF", "refs/pull/1/merge")
	require.NoError(t, releaseImagesPlanCmd().Run(t.Context(), []string{"plan", "--runtime-roster", roster, "--release-platforms", "linux/arm64"}))

	body, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Contains(t, string(body), `build-matrix={"include":[{"target":"go","name":"runtime-go","arch":"arm64"}]}`)
	require.Contains(t, string(body), `image-matrix={"include":[{"target":"go","name":"runtime-go","archs":["arm64"]}]}`)
	require.NotContains(t, string(body), "candidate-tag")
	require.Contains(t, string(body), `matrix-json=[{"platform":"linux/arm64","suffix":"arm64"}]`)
	require.NoError(t, os.WriteFile(output, nil, 0600))
	require.Error(t, releaseImagesPlanCmd().Run(t.Context(), []string{"plan", "--runtime-roster", roster, "--release-platforms", "linux/arm64", "--runner-input", "build-runs-on-linux-amd64=amd64"}))

	body, err = os.ReadFile(output)
	require.NoError(t, err)
	require.Empty(t, body, "runner refusal must precede all matrix output")
	require.ErrorContains(t, releaseImagesPlanCmd().Run(t.Context(), []string{"plan", "--runtime-roster", roster, "--tag", "v1.2.3"}), "cannot be combined")
}
