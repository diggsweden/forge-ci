// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const preImportBase = "2e8d94e287335b5cb6c506fd1cdb504dc21ea4f0"

func TestBlackboxGrader_SelectsTrustedBase(t *testing.T) {
	t.Parallel()

	github := jobStep(t, ".github/workflows/self-pullrequest.yml", "integration-testsuite", "Materialize the base revision's grader")
	forgejo := workflowStep(t, "self-pullrequest.yml", "blackbox", "Run the strict black-box suite")
	require.Equal(t, "${{ github.event.pull_request.base.sha }}", github.Env["GRADE_BASE"])
	require.Equal(t, "${{ forgejo.event.pull_request.base.sha }}", forgejo.Env["GRADE_BASE"])

	var pipeline struct {
		Blackbox struct {
			Script []string `yaml:"script"`
		} `yaml:"self-blackbox"`
	}
	loadYAML(t, ".gitlab-ci.yml", &pipeline)
	gitlab := strings.Join(pipeline.Blackbox.Script, "\n")

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			testGraderSelection(t, format, github.Run, forgejo.Run, gitlab)
		})
	}
}

func testGraderSelection(t *testing.T, format, github, forgejo, gitlab string) {
	t.Helper()

	wrongWidth := preImportBase
	if format == "sha1" {
		wrongWidth = strings.Repeat("a", 64)
	}

	checkout := newSandbox(t, "candidate")
	bases := graderHistory(t, checkout, format, wrongWidth)

	type selection struct{ name, base, want string }

	tests := []selection{
		{"ordinary", bases["ordinary"], "base"},
		{"unknown_without_suite", bases["unknown_without_suite"], ""},
		{"abbreviated", bases["ordinary"][:12], ""},
		{"wrong_width_tag", wrongWidth, ""},
	}

	if format == "sha1" {
		tests = append(tests, selection{"pre_import", preImportBase, "frozen"})
	} else {
		tests = append(tests, selection{"sha1_length_prefix", bases["ordinary"][:40], ""})
	}

	for _, provider := range []struct{ name, script string }{
		{"github", github},
		{"forgejo", forgejo},
		{"gitlab_target", gitlab},
		{"gitlab_diff_base", gitlab},
	} {
		if provider.name == "github" && format != "sha1" {
			continue
		}

		for _, tc := range tests {
			t.Run(provider.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				box := newSandbox(t, "grader")
				base := tc.base
				env := []string{
					"PATH=" + checkout.root + "/tools:" + os.Getenv("PATH"),
					"RUNNER_TEMP=" + box.root, "CHECKOUT=" + checkout.root,
				}

				switch provider.name {
				case "gitlab_target":
					env = append(env, "CI_PROJECT_DIR="+checkout.root, "CI_MERGE_REQUEST_TARGET_BRANCH_SHA="+base, "CI_MERGE_REQUEST_DIFF_BASE_SHA="+bases["candidate"])
				case "gitlab_diff_base":
					env = append(env, "CI_PROJECT_DIR="+checkout.root, "CI_MERGE_REQUEST_DIFF_BASE_SHA="+base)
				default:
					env = append(env, "GRADE_BASE="+base)
				}

				got := box.run("cd \"$CHECKOUT\" || exit 2\n"+provider.script, env...)
				if tc.want == "" {
					require.Equal(t, 1, got.status, got.stderr)
					require.NoFileExists(t, box.argvLog)
					require.NoFileExists(t, filepath.Join(box.root, "grading/blackbox/suite"))

					return
				}

				require.Zero(t, got.status, got.stderr)

				if provider.name == "github" {
					require.Equal(t, tc.want+"-bootstrap", readSandboxFile(t, box, "grading/scripts/bootstrap/source"))

					for file, suffix := range map[string]string{"suite": "-suite", ".mise.toml": "-manifest", "mise.lock": "-lock"} {
						require.Equal(t, tc.want+suffix, readSandboxFile(t, box, "grading/blackbox/"+file))
					}

					return
				}

				requireGraderCalls(t, box, tc.want)
			})
		}
	}
}

// Forgejo and GitLab remove the grader on exit. Inspect it at each mise call.
func requireGraderCalls(t *testing.T, box *sandbox, source string) {
	t.Helper()

	var want []string
	for _, args := range [][]string{
		{"trust", ".mise.toml"},
		{"install", "--locked", "go", "java", "rust"},
		{"exec", "--no-deps", "go", "java", "rust", "--", "mise", "install", "--locked"},
		{"exec", "--", "./scripts/validate-strict-profile-contract.sh"},
		{"exec", "--", "go", "test", "-tags=blackbox", "-count=1", "-timeout", "35m", "./tests/blackbox/..."},
	} {
		want = append(want, source+"-suite", source+"-manifest", source+"-lock")
		want = append(want, args...)
	}

	require.Equal(t, want, box.argv())
}

// Git replacement refs stand in for historical objects even in shallow checkouts.
// The unknown commit also has bootstrap scripts, so GitHub cannot refuse it
// merely because its second archive input is missing.
func graderHistory(t *testing.T, box *sandbox, format, wrongWidth string) map[string]string {
	t.Helper()

	box.write("tools/mise", `#!/bin/bash
set -eu
printf '%s\0' "$(<suite)" "$(<.mise.toml)" "$(<mise.lock)" "$@" >>"$FAKE_ARGV_LOG"
`, 0o700)

	setup := box.run(`set -euo pipefail
git init -q --object-format="$FORMAT"
git config user.name Fixture
git config user.email fixture@example.invalid
mkdir -p scripts/bootstrap frozen
printf frozen-bootstrap >scripts/bootstrap/source
printf frozen-suite >frozen/suite
git add scripts frozen
git commit -qm pre-import
if [[ "$FORMAT" == sha1 ]]; then
  git update-ref "refs/replace/$PRE_IMPORT" HEAD
  git update-ref refs/replace/70ce99373b1f2ce0da93639018df59b01c50406c HEAD:frozen
  git update-ref refs/replace/1c419a6a57225b927c3f338537c1c727d938e590 "$(printf frozen-manifest | git hash-object -w --stdin)"
  git update-ref refs/replace/238244a27640bbaa8403ddeb6101accc07aa1f5e "$(printf frozen-lock | git hash-object -w --stdin)"
fi
git rev-parse HEAD
mkdir blackbox
for revision in base candidate; do
  printf '%s-bootstrap' "$revision" >scripts/bootstrap/source
  printf '%s-suite' "$revision" >blackbox/suite
  printf '%s-manifest' "$revision" >blackbox/.mise.toml
  printf '%s-lock' "$revision" >blackbox/mise.lock
  git add scripts blackbox
  git commit -qm "$revision"
  git rev-parse HEAD
done
# Wrong-width IDs must be rejected even when Git resolves them as refs.
git tag "$WRONG_WIDTH" HEAD
`, "PRE_IMPORT="+preImportBase, "FORMAT="+format, "WRONG_WIDTH="+wrongWidth)
	require.Zero(t, setup.status, setup.stderr)
	revs := strings.Fields(setup.stdout)
	require.Len(t, revs, 3)

	return map[string]string{"unknown_without_suite": revs[0], "ordinary": revs[1], "candidate": revs[2]}
}
