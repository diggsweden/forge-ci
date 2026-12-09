// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// exampleCall matches an example job that calls one of this repository's
// reusable workflows, and captures the workflow's file name.
var exampleCall = regexp.MustCompile(`^diggsweden/forge-ci/\.github/workflows/([A-Za-z0-9._-]+\.yml)@`)

// forgejoActionCall matches a step that calls one of this repository's
// Forgejo composite actions, capturing the action directory name.
var forgejoActionCall = regexp.MustCompile(`/\.forgejo/actions/([A-Za-z0-9._-]+)@`)

type actionInputContract struct {
	Inputs map[string]struct {
		Required bool `yaml:"required"`
	} `yaml:"inputs"`
}

type workflowCallContract struct {
	On struct {
		WorkflowCall struct {
			Inputs map[string]struct {
				Required bool `yaml:"required"`
			} `yaml:"inputs"`
			Secrets map[string]any `yaml:"secrets"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
}

// The examples are what adopters copy, and actionlint cannot check the
// inputs of a reusable workflow it fetches remotely. Every GitHub example call
// of this repository's workflows passes only inputs and secrets the called
// workflow declares, and every input it requires, so a renamed or removed
// input breaks this test instead of the first adopter's release.
func TestExampleCalls_MatchTheCalledWorkflows(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	contracts := map[string]workflowCallContract{}
	calls := 0

	err := filepath.WalkDir(filepath.Join(root, "examples"), func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || filepath.Ext(path) != ".yml" || strings.Contains(path, string(filepath.Separator)+"forgejo"+string(filepath.Separator)) {
			return walkErr
		}

		body, err := os.ReadFile(path)
		require.NoError(t, err)

		var example struct {
			Jobs map[string]struct {
				Uses    string         `yaml:"uses"`
				With    map[string]any `yaml:"with"`
				Secrets any            `yaml:"secrets"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(body, &example), path)

		for jobName, job := range example.Jobs {
			match := exampleCall.FindStringSubmatch(job.Uses)
			if match == nil {
				continue
			}

			calls++

			contract, known := contracts[match[1]]
			if !known {
				called, readErr := os.ReadFile(filepath.Join(root, ".github", "workflows", match[1]))
				require.NoError(t, readErr, "%s job %q calls a workflow this repository does not have", path, jobName)
				require.NoError(t, yaml.Unmarshal(called, &contract), match[1])
				contracts[match[1]] = contract
			}

			checkExampleCall(t, path+" job "+jobName, match[1], contract, job.With, job.Secrets)
		}

		return nil
	})
	require.NoError(t, err)
	require.Positive(t, calls, "no example calls a reusable workflow; the guard has drifted")
}

func checkExampleCall(t *testing.T, where, workflow string, contract workflowCallContract, with map[string]any, secrets any) {
	t.Helper()

	declared := contract.On.WorkflowCall

	for input := range with {
		if _, ok := declared.Inputs[input]; !ok {
			t.Errorf("%s passes %s an input it does not declare: %s", where, workflow, input)
		}
	}

	for input, spec := range declared.Inputs {
		if _, passed := with[input]; spec.Required && !passed {
			t.Errorf("%s leaves out %s's required input %s", where, workflow, input)
		}
	}

	// `secrets: inherit` is a string and names nothing to check.
	mapping, isMap := secrets.(map[string]any)
	if !isMap {
		return
	}

	for secret := range mapping {
		if _, ok := declared.Secrets[secret]; !ok {
			t.Errorf("%s passes %s a secret it does not declare: %s", where, workflow, secret)
		}
	}
}

// Every Forgejo composite action call under examples/ and
// test/live/fixtures/consumers/ must pass only inputs the action declares in
// .forgejo/actions/<name>/action.yml (and every required input), so renaming
// or removing an action input breaks unit tests instead of live Forgejo runs.
func TestForgejoActionCalls_MatchDeclaredActionInputs(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	contracts := map[string]actionInputContract{}
	calls := 0

	for _, tree := range []string{"examples", filepath.Join("test", "live", "fixtures", "consumers")} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || filepath.Ext(path) != ".yml" {
				return walkErr
			}

			body, err := os.ReadFile(path)
			require.NoError(t, err)

			var wf struct {
				Jobs map[string]struct {
					Steps []struct {
						Name string         `yaml:"name"`
						Uses string         `yaml:"uses"`
						With map[string]any `yaml:"with"`
					} `yaml:"steps"`
				} `yaml:"jobs"`
			}
			if yaml.Unmarshal(body, &wf) != nil {
				return nil //nolint:nilerr // non-workflow YAML files in examples/ do not match the workflow schema
			}

			for jobName, job := range wf.Jobs {
				for _, step := range job.Steps {
					match := forgejoActionCall.FindStringSubmatch(step.Uses)
					if match == nil {
						continue
					}

					actionName := match[1]
					calls++

					contract, known := contracts[actionName]
					if !known {
						actionPath := filepath.Join(root, ".forgejo", "actions", actionName, "action.yml")
						raw, readErr := os.ReadFile(actionPath)
						require.NoError(t, readErr, "%s job %q calls a Forgejo action this repository does not have: %s", path, jobName, actionName)
						require.NoError(t, yaml.Unmarshal(raw, &contract), actionPath)
						contracts[actionName] = contract
					}

					where := path + " job " + jobName

					for input := range step.With {
						if _, ok := contract.Inputs[input]; !ok {
							t.Errorf("%s passes Forgejo action %s an undeclared input: %s", where, actionName, input)
						}
					}

					for input, spec := range contract.Inputs {
						if _, passed := step.With[input]; spec.Required && !passed {
							t.Errorf("%s leaves out Forgejo action %s's required input: %s", where, actionName, input)
						}
					}
				}
			}

			return nil
		})
		require.NoError(t, err)
	}

	require.Positive(t, calls, "no Forgejo action calls found; the guard has drifted")
}
