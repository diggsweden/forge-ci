// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

func TestImagePublishers_ForwardTrustedTrivyInputs(t *testing.T) {
	t.Parallel()

	for workflow, name := range map[string]string{
		"base-image-lifecycle.yml": "Scan and publish the unsigned candidate",
		"release-images.yml":       "Scan and publish the image candidates",
		"runtime-images.yml":       "Scan layouts and publish candidates with native evidence",
		"snapshot-images.yml":      "Publish verified snapshot and receipt",
	} {
		t.Run(workflow, func(t *testing.T) {
			t.Parallel()

			var inputSpec struct {
				On struct {
					WorkflowCall struct {
						Inputs map[string]actionInput `yaml:"inputs"`
					} `yaml:"workflow_call"`
				} `yaml:"on"`
			}
			loadYAML(t, ".forgejo/workflows/"+workflow, &inputSpec)

			job := "publish"
			if workflow == "runtime-images.yml" {
				job = "assemble"
			}

			publish := workflowStep(t, workflow, job, name)
			for env, input := range map[string]string{
				"TRIVY_VULN_MIRROR": "trivy-db-repository", "TRIVY_JAVA_MIRROR": "trivy-java-db-repository",
				"TRIVY_STAGED_CACHE": "trivy-cache-dir", "TRIVY_STAGED_MAX_AGE": "trivy-db-max-age",
			} {
				require.Contains(t, inputSpec.On.WorkflowCall.Inputs, input)
				require.Empty(t, inputSpec.On.WorkflowCall.Inputs[input].Default)
				require.Equal(t, "${{ inputs['"+input+"'] }}", publish.Env[env])
			}

			box := newSandbox(t, "trivy-db")
			box.write("source/.keep", "", 0o600)

			const snapshot = ".forgejo/bin/snapshot-images.sh"
			box.write(snapshot, string(reporoot.ReadFile(t, snapshot)), 0o600)
			box.write(".engine/bin/forge-ci", `#!/usr/bin/env bash
if [[ "$1 $2" == 'container login' ]]; then cat >/dev/null; exit; fi
printf '%s\0' "$@" >"$FAKE_ARGV_LOG"
exit 65
`, 0o700)

			env := []string{
				"GITHUB_WORKSPACE=" + box.root, "RUNNER_TEMP=" + box.root, "HELPERS_DIR=" + box.root, "SNAPSHOT_HELPERS=" + box.root,
				"IMAGE_NAME=app", "IMAGE_PLAN_JSON={}", "PARENT_BASE_JSON=", "IMAGE_REPOSITORY=registry.example/team/app",
				"RELEASE_SHA=cccc", "RELEASE_TAG=v1.0.0", "IMAGE_ARTIFACT_NAMESPACE=images", "STAGE_REQUIRED=true", "STAGE_FLAVORS=base",
				"REGISTRY_TOKEN=fixture-token", "REGISTRY_USER=team", "FORGEJO_SERVER=https://forge.example", "FORGEJO_REPO=team/app",
				"BASE_IMAGES_ADMIN_VULNERABILITIES=true", "RELEASE_IMAGES_ADMIN_VULNERABILITIES=true",
				"SNAPSHOT_ADMIN_APPLICATION_TESTS=true", "SNAPSHOT_ADMIN_VULNERABILITIES=true", "SNAPSHOT_REGISTRY_PASSWORD=fixture-token",
				"SNAPSHOT_REGISTRY_USER=team", "SNAPSHOT_SERVER=https://forge.example", "SNAPSHOT_REPOSITORY=team/app",
			}
			if job == "assemble" {
				box.write(".engine/bin/trivy", "#!/bin/sh\nexit 0\n", 0o700)
				box.write(".engine/bin/git", "#!/bin/sh\necho cccc\n", 0o700)
				env = append(env, "PATH="+box.root+"/.engine/bin:/usr/bin:/bin", "RUNTIME_LAYER_ROOT="+box.root,
					"RUNTIME_IMAGES_ADMIN_VULNERABILITIES=true", "TARGET=base", "PLATFORM_MATRIX=[]",
					"RUNTIME_IMAGE_NAMESPACE=registry.example/team", "SOURCE_SHA=cccc", "RUNTIME_RUN_ID=1-1",
					"PUBLICATION_REF=refs/heads/main", "REGISTRY_AUTH_FILE=/auth.json")
			}

			for _, tc := range []struct {
				name string
				env  []string
				args []string
			}{
				{name: "connected"},
				{name: "mirror", env: []string{"TRIVY_VULN_MIRROR=registry.example/trivy:2", "TRIVY_JAVA_MIRROR=registry.example/java:1"},
					args: []string{"--trivy-db-repository", "registry.example/trivy:2", "--trivy-java-db-repository", "registry.example/java:1"}},
				{name: "cache", env: []string{"TRIVY_STAGED_CACHE=/runner data/trivy", "TRIVY_STAGED_MAX_AGE=48h"},
					args: []string{"--trivy-cache-dir", "/runner data/trivy", "--trivy-db-max-age", "48h"}},
				{name: "incomplete cache reaches validator", env: []string{"TRIVY_STAGED_CACHE=/runner/trivy"},
					args: []string{"--trivy-cache-dir", "/runner/trivy", "--trivy-db-max-age", ""}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					got := box.run(publish.Run, slices.Concat(env, tc.env)...)
					require.Equal(t, 65, got.status, got.stderr)

					argv := box.argv()

					var flags []string

					for i, arg := range argv {
						if strings.HasPrefix(arg, "--trivy-") {
							require.Less(t, i+1, len(argv))
							flags = append(flags, arg, argv[i+1])
						}
					}

					require.Equal(t, tc.args, flags)
				})
			}
		})
	}
}

func TestSnapshotPublisher_RetainsEvidenceWithoutAFailedReceipt(t *testing.T) {
	t.Parallel()

	const workflow = "snapshot-images.yml"

	publish := workflowStep(t, workflow, "publish", "Publish verified snapshot and receipt")
	receipt := workflowStep(t, workflow, "publish", "Retain receipt")
	evidence := workflowStep(t, workflow, "publish", "Retain scan evidence")
	require.Equal(t, "publish", publish.ID)
	require.Empty(t, receipt.If, "receipt upload must require the normal success condition")
	require.Equal(t, "${{ !cancelled() && (steps.publish.outcome == 'success' || steps.publish.outcome == 'failure') }}", evidence.If)
	require.NotContains(t, evidence.Run, "snapshot-receipts")
	require.Contains(t, evidence.Run, "--if-no-files ignore")
}
