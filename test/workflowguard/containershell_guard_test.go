// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// bashOnly matches syntax dash rejects or misreads: arrays, [[ ]], array
// expansion, here-strings and ANSI-C quoting with an escape ($'\n'), which dash
// reads as a literal dollar sign and string. Comments are not stripped, so a
// step that needs one of these in a comment must reword it.
var bashOnly = regexp.MustCompile(`\w\+?=\(|\[\[ |\$\{\w+\[@\]\}|<<<|\$'\\`)

// A step in a job that runs in a container gets GitHub's default shell there,
// sh, which is dash on Debian images. lint-nanolinter built its arguments in a
// bash array and every pull-request gate failed with `Syntax error: "("
// unexpected` before the lint ran, and the GitHub release job kept the
// newline `${KEY%$'\n'}` was meant to strip, so the Cosign public key no
// longer matched its pinned digest. Steps on the runner itself default to bash
// and are not checked.
func TestContainerJobSteps_ArePOSIXShell(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(reporoot.Path(t), ".github", "workflows")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	checked := 0

	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".yml" {
			continue
		}

		body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		require.NoError(t, err)

		var workflow struct {
			Defaults struct {
				Run struct {
					Shell string `yaml:"shell"`
				} `yaml:"run"`
			} `yaml:"defaults"`
			Jobs map[string]struct {
				Container any `yaml:"container"`
				Defaults  struct {
					Run struct {
						Shell string `yaml:"shell"`
					} `yaml:"run"`
				} `yaml:"defaults"`
				Steps []struct {
					Name  string `yaml:"name"`
					Run   string `yaml:"run"`
					Shell string `yaml:"shell"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(body, &workflow), entry.Name())

		for jobName, job := range workflow.Jobs {
			if job.Container == nil || job.Defaults.Run.Shell != "" || workflow.Defaults.Run.Shell != "" {
				continue
			}

			for _, step := range job.Steps {
				if step.Run == "" || step.Shell != "" {
					continue
				}

				checked++

				if match := bashOnly.FindString(step.Run); match != "" {
					t.Errorf("%s job %q step %q uses bash-only %q but runs under the container's sh", entry.Name(), jobName, step.Name, match)
				}
			}
		}
	}

	require.Positive(t, checked, "no container job steps were found; the guard has drifted")
}

// The pattern names each construct by a line that has broken a container
// step, and leaves the POSIX forms that replace them alone.
func TestBashOnlyPattern_MatchesWhatDashMisreads(t *testing.T) {
	t.Parallel()

	for line, bashOnlyWant := range map[string]bool{
		`args=(--a --b)`:                        true,
		`if [[ -n "$x" ]]; then`:                true,
		`run "${args[@]}"`:                      true,
		`grep x <<<"$y"`:                        true,
		`printf '%s\n' "${KEY%$'\n'}" >"$file"`: true,
		`key=$(printf '%s' "${KEY}")`:           false,
		`printf '%s\n' "${key}" >"${file}"`:     false,
		`grep -q 'x$' file`:                     false,
		`if [ -n "$x" ]; then`:                  false,
	} {
		if got := bashOnly.MatchString(line); got != bashOnlyWant {
			t.Errorf("bashOnly.MatchString(%q) = %v, want %v", line, got, bashOnlyWant)
		}
	}
}

// TestRunSteps_InterpolateNoExpression: the forge pastes a ${{ }} value into
// a run: script before the shell parses it, so a step output, an input or a
// need's output that holds a quote or $( ) runs as code. A step passes each
// such value through env: and reads the variable instead. No expression is
// exempt: even a constant reads as well from env.
func TestRunSteps_InterpolateNoExpression(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	checked := 0

	for _, dir := range []string{".github/workflows", ".github/actions", ".forgejo/workflows", ".forgejo/actions"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(path) != ".yml" {
				return err
			}

			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}

			rel, _ := filepath.Rel(root, path)
			for _, line := range interpolatedRunLines(t, body) {
				t.Errorf("%s:%d interpolates an expression into run:; pass it through env: and read the variable", rel, line)
			}

			checked++

			return nil
		}))
	}

	require.Greater(t, checked, 70, "the walk found too few workflows and actions; did the layout change?")
}

// The walk finds an expression in any run: of a job step or a composite
// action step, and leaves env: values and other keys alone.
func TestInterpolatedRunLines_FindsEveryRunExpression(t *testing.T) {
	t.Parallel()

	body := []byte(`jobs:
  a:
    steps:
      - env:
          VERSION: ${{ steps.x.outputs.version }}
        run: forge-ci version bump
      - run: |
          echo "${{ inputs.name }}"
runs:
  steps:
    - run: echo '${{ matrix.arch }}'
      shell: bash
`)
	require.Equal(t, []int{7, 11}, interpolatedRunLines(t, body))
}

func interpolatedRunLines(t *testing.T, body []byte) []int {
	t.Helper()

	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal(body, &doc))

	var lines []int

	var walk func(node *yaml.Node)

	walk = func(node *yaml.Node) {
		if node.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(node.Content); i += 2 {
				key, value := node.Content[i], node.Content[i+1]
				if key.Value == "run" && value.Kind == yaml.ScalarNode && strings.Contains(value.Value, "${{") {
					lines = append(lines, key.Line)
				}
			}
		}

		for _, child := range node.Content {
			walk(child)
		}
	}
	walk(&doc)

	return lines
}
