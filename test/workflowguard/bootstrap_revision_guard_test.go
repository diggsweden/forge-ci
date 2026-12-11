// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type bootstrapWorkflow struct {
	Jobs map[string]struct {
		With  map[string]string `yaml:"with"`
		Steps []struct {
			ID   string            `yaml:"id"`
			Uses string            `yaml:"uses"`
			Run  string            `yaml:"run"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func readBootstrapWorkflow(t *testing.T, path string) bootstrapWorkflow {
	t.Helper()

	body, err := os.ReadFile(path)
	require.NoError(t, err)

	var workflow bootstrapWorkflow
	require.NoError(t, yaml.Unmarshal(body, &workflow))

	return workflow
}

// resolvedForgeCIRepository is the repository the resolver admitted. Jobs take
// it from there rather than re-reading job.workflow_repository, which is empty
// on GitHub Enterprise Server.
const resolvedForgeCIRepository = "${{ needs.resolve-bootstrap.outputs.forge-ci-repository }}"

// TestBootstrapResolver_TakesTheEngineFromTheWorkflowPin: the repository and
// the commit are the ones GitHub records for the resolver's own file, which
// the caller's uses: line pins, never an input or a variable. GitHub
// Enterprise Server records neither, and the GitHub layer stops there.
func TestBootstrapResolver_TakesTheEngineFromTheWorkflowPin(t *testing.T) {
	t.Parallel()
	workflow := readBootstrapWorkflow(t, filepath.Join(reporoot.Path(t), ".github", "workflows", "resolve-forge-ci-bootstrap.yml"))

	steps := workflow.Jobs["resolve"].Steps
	require.NotEmpty(t, steps)
	require.Equal(t, "engine", steps[0].ID, "the engine is resolved before anything reads it")
	require.Equal(t, map[string]string{
		"REPOSITORY":        "${{ job.workflow_repository }}",
		"COMMIT":            "${{ job.workflow_sha }}",
		"PULL_REQUEST_HEAD": "${{ github.event.pull_request.head.sha }}",
	}, steps[0].Env)

	commit := strings.Repeat("a", 40)

	for _, tc := range []struct {
		name, repository, commit, say string
		status                        int
	}{
		{"enterprise server", "", "", "needs github.com", 78},
		{"no commit", "examplescope/forge-ci", "", "needs github.com", 78},
		{"no repository", "", commit, "needs github.com", 78},
		{"no slash", "noslash", commit, "must be owner/name", 1},
		{"dot segment", "owner/../name", commit, "must be owner/name", 1},
		{"extra segment", "owner/name/extra", commit, "must be owner/name", 1},
		{"release tag", "examplescope/forge-ci", "v0.90.0", "full engine commit", 1},
		{"short commit", "examplescope/forge-ci", commit[:12], "full engine commit", 1},
		{"sha-256 object id", "examplescope/forge-ci", strings.Repeat("a", 64), "full engine commit", 1},
		{"pinned", "examplescope/forge-ci", commit, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			output := filepath.Join(t.TempDir(), "outputs")
			cmd := exec.CommandContext(t.Context(), testBash(t), "--noprofile", "--norc", "-c", steps[0].Run)
			cmd.Env = []string{"PATH=/usr/bin:/bin", "REPOSITORY=" + tc.repository, "COMMIT=" + tc.commit, "GITHUB_OUTPUT=" + output}

			out, err := cmd.CombinedOutput()
			if tc.say != "" {
				require.Error(t, err, "%s", out)
				require.Contains(t, string(out), tc.say)
				require.Equal(t, tc.status, cmd.ProcessState.ExitCode())

				_, statErr := os.Stat(output)
				require.True(t, os.IsNotExist(statErr))

				return
			}

			require.NoError(t, err, "%s", out)
			body, err := os.ReadFile(output)
			require.NoError(t, err)
			require.Equal(t, "repository="+tc.repository+"\ncommit="+tc.commit+"\n", string(body))
		})
	}
}

// TestBootstrapResolver_TakesThePullRequestHeadOnlyForItsOwnMergeRun: a
// repository's own pull_request run calls the layer by ./ path, and GitHub
// records the synthetic merge commit as the workflow's commit. The engine is
// the head, whose tree records the engine checksums. Every other run keeps
// the commit GitHub records: another repository's, a pull_request_target
// run's, or a call pinned to a commit other than the run's.
func TestBootstrapResolver_TakesThePullRequestHeadOnlyForItsOwnMergeRun(t *testing.T) {
	t.Parallel()
	workflow := readBootstrapWorkflow(t, filepath.Join(reporoot.Path(t), ".github", "workflows", "resolve-forge-ci-bootstrap.yml"))
	script := workflow.Jobs["resolve"].Steps[0].Run

	merge, head, pin := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)

	for _, tc := range []struct {
		name, event, repository, run, commit, want string
	}{
		{"own pull request", "pull_request", "examplescope/forge-ci", "examplescope/forge-ci", merge, head},
		{"consumer pull request", "pull_request", "examplescope/forge-ci", "team/app", pin, pin},
		{"own call pinned elsewhere", "pull_request", "examplescope/forge-ci", "examplescope/forge-ci", pin, pin},
		{"pull_request_target", "pull_request_target", "examplescope/forge-ci", "examplescope/forge-ci", merge, merge},
		{"push", "push", "examplescope/forge-ci", "examplescope/forge-ci", merge, merge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			output := filepath.Join(t.TempDir(), "outputs")
			cmd := exec.CommandContext(t.Context(), testBash(t), "--noprofile", "--norc", "-c", script)
			cmd.Env = []string{
				"PATH=/usr/bin:/bin", "GITHUB_OUTPUT=" + output,
				"REPOSITORY=" + tc.repository, "COMMIT=" + tc.commit, "PULL_REQUEST_HEAD=" + head,
				"GITHUB_EVENT_NAME=" + tc.event, "GITHUB_REPOSITORY=" + tc.run, "GITHUB_SHA=" + merge,
			}

			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			body, err := os.ReadFile(output)
			require.NoError(t, err)
			require.Equal(t, "repository="+tc.repository+"\ncommit="+tc.want+"\n", string(body))
		})
	}
}

func TestOnlyTheResolver_ReadsTheWorkflowPin(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	for _, dir := range []string{filepath.Join(root, ".github", "workflows"), filepath.Join(root, ".github", "actions")} {
		require.NoError(t, filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(path) != ".yml" {
				return err
			}

			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}

			want := 0

			switch filepath.Base(path) {
			case "resolve-forge-ci-bootstrap.yml",
				"lint-nanolinter.yml",
				"lint-megalinter.yml",
				"build-xcode-ios.yml",
				"publish-apple-appstore.yml":
				want = 1
			}

			for _, context := range []string{"job.workflow_repository", "job.workflow_sha"} {
				require.Equal(t, want, strings.Count(string(body), context+" }}"),
					"%s reads %s; take the resolver's outputs (needs.resolve-bootstrap.outputs.*) instead", path, context)
			}

			return nil
		}))
	}
}

// TestBootstrapResolver_AdmitsOnlyDigests runs the resolver's image
// admission: every image line is a digest, or empty where the caller marked
// it as run only when its plan asks for it.
func TestBootstrapResolver_AdmitsOnlyDigests(t *testing.T) {
	t.Parallel()
	workflow := readBootstrapWorkflow(t, filepath.Join(reporoot.Path(t), ".github", "workflows", "resolve-forge-ci-bootstrap.yml"))
	script := bootstrapSelectionScript(t, workflow, "admit")

	base := "ghcr.io/diggsweden/forge-ci-runtime-base@sha256:" + strings.Repeat("b", 64)

	for _, tc := range []struct {
		name, images, say string
	}{
		{"digest", "runtime-image=" + base + "\n", ""},
		{"no images", "", ""},
		{"optional family left out", "runtime-image=" + base + "\nruntime-image-go?=\n", ""},
		{"optional family by digest", "runtime-image-go?=" + base + "\n", ""},
		{"tagged image", "runtime-image=ghcr.io/diggsweden/forge-ci-runtime-base:v0.90.0\n", "runtime-image must be a runtime image pinned by digest"},
		{"empty required image", "runtime-image-full=\n", "runtime-image-full must be a runtime image pinned by digest"},
		{"tagged optional image", "runtime-image-java?=ghcr.io/x/forge-ci-runtime-java-25:sha-abcdef0\n", "runtime-image-java must be"},
		{"not a line", "ghcr.io/x@sha256:" + strings.Repeat("c", 64) + "\n", "is not input=reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), testBash(t), "--noprofile", "--norc", "-c", script)
			cmd.Env = []string{"PATH=/usr/bin:/bin", "IMAGES=" + tc.images, "CONTAINER_USER=1001:0"}

			out, err := cmd.CombinedOutput()
			if tc.say == "" {
				require.NoError(t, err, "%s", out)

				return
			}

			require.Error(t, err, "%s", out)
			require.Contains(t, string(out), tc.say)
		})
	}
}

// TestPRQuality_LintersResolveTheirOwnEngine: a lint workflow is callable on
// its own, so it resolves the engine from its own pin rather than taking a
// repository or a commit from its caller.
func TestPRQuality_LintersResolveTheirOwnEngine(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	workflow := readBootstrapWorkflow(t, filepath.Join(root, ".github", "workflows", "pullrequest-orchestrator.yml"))

	for _, job := range []string{"nanolinter", "megalinter", "swift"} {
		for _, input := range []string{binaryRefInput, "forge-ci-repository"} {
			_, passed := workflow.Jobs[job].With[input]
			require.False(t, passed, "%s passes %s", job, input)
		}
	}

	for _, name := range []string{"lint-nanolinter.yml", "lint-megalinter.yml", "lint-swift.yml"} {
		wf := readBootstrapWorkflow(t, filepath.Join(root, ".github", "workflows", name))
		_, hasResolveJob := wf.Jobs["resolve-bootstrap"]

		hasInlineResolveStep := false

		for _, job := range wf.Jobs {
			for _, step := range job.Steps {
				if step.ID == "resolve-bootstrap" &&
					step.Env["REPOSITORY"] == "${{ job.workflow_repository }}" &&
					step.Env["COMMIT"] == "${{ job.workflow_sha }}" {
					hasInlineResolveStep = true
				}
			}
		}

		require.True(t, hasResolveJob || hasInlineResolveStep, "%s has neither a resolve-bootstrap job nor an inline resolve-bootstrap step", name)
	}
}

func bootstrapSelectionScript(t *testing.T, workflow bootstrapWorkflow, id string) string {
	t.Helper()

	for _, step := range workflow.Jobs["resolve"].Steps {
		if step.ID == id {
			return step.Run
		}
	}

	t.Fatalf("missing bootstrap selection step %s", id)

	return ""
}

// resolvedEngineCommit is how a workflow names its engine: the commit its
// own uses: pin resolves to, as the resolver read it from GitHub.
const resolvedEngineCommit = "${{ needs.resolve-bootstrap.outputs.forge-ci-sha }}"

type reusableWorkflow struct {
	On struct {
		WorkflowCall struct {
			Inputs map[string]struct {
				Default any `yaml:"default"`
			} `yaml:"inputs"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Jobs map[string]struct {
		Uses string            `yaml:"uses"`
		With map[string]string `yaml:"with"`
	} `yaml:"jobs"`
}

func readReusableWorkflows(t *testing.T) map[string]reusableWorkflow {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(reporoot.Path(t), ".github", "workflows", "*.yml"))
	require.NoError(t, err)

	workflows := map[string]reusableWorkflow{}

	for _, path := range paths {
		body, err := os.ReadFile(path)
		require.NoError(t, err)

		var workflow reusableWorkflow
		require.NoError(t, yaml.Unmarshal(body, &workflow), path)

		workflows[filepath.Base(path)] = workflow
	}

	return workflows
}

// TestRuntimeImageDefaults_ResolveTheServingRepository keeps every runtime
// image input free of a default. A literal default names one registry and one
// release, so a fork serving these workflows, or a caller on a later release,
// ran upstream's older image without asking for it; the caller passes the
// digest of the release it calls instead.
func TestRuntimeImageDefaults_ResolveTheServingRepository(t *testing.T) {
	t.Parallel()

	for name, workflow := range readReusableWorkflows(t) {
		for input, spec := range workflow.On.WorkflowCall.Inputs {
			if strings.HasPrefix(input, "runtime-image") {
				require.Emptyf(t, spec.Default, "%s: input %s defaults to a fixed image; leave it without a default and pass the digest", name, input)
			}
		}
	}
}

// TestLayer_TakesNoEngineCommitInput keeps one pin per call: no workflow of
// the GitHub layer declares an engine commit input or passes one to a local
// workflow, so the commit a run executes is always the one its uses: line
// names.
func TestLayer_TakesNoEngineCommitInput(t *testing.T) {
	t.Parallel()

	workflows := readReusableWorkflows(t)
	require.NotEmpty(t, workflows)

	for name, workflow := range workflows {
		_, declared := workflow.On.WorkflowCall.Inputs[binaryRefInput]
		require.Falsef(t, declared, "%s declares %s", name, binaryRefInput)

		for jobName, job := range workflow.Jobs {
			_, passed := job.With[binaryRefInput]
			require.Falsef(t, passed, "%s/%s passes %s", name, jobName, binaryRefInput)
		}
	}
}
