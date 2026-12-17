// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"maps"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestWorkflowGuard_CanonicalConsumerIntegratedWorkflowContract(t *testing.T) {
	t.Parallel()

	documents := map[string][]byte{}

	for _, entry := range reporoot.ReadDir(t, ".github/workflows") {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yml") {
			documents[entry.Name()] = reporoot.ReadFile(t, ".github/workflows/"+entry.Name())
		}
	}

	_, exists := documents["canonical-cli-bootstrap.yml"]
	require.False(t, exists, "the legacy build-from-source bootstrap workflow was removed")

	failures, err := internalContractViolations(documents)
	require.NoError(t, err)
	require.Empty(t, failures)
}

type canonicalConsumerStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	With map[string]any    `yaml:"with"`
}

func TestWorkflowGuard_CanonicalConsumerActionOrder(t *testing.T) {
	t.Parallel()

	var action struct {
		Outputs map[string]struct {
			Value string `yaml:"value"`
		} `yaml:"outputs"`
		Runs struct {
			Steps []canonicalConsumerStep `yaml:"steps"`
		} `yaml:"runs"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/actions/consume-canonical-cli/action.yml"), &action))
	require.Len(t, action.Runs.Steps, 2)

	// The one admission of the engine identity and runtime image digest runs
	// first, before the engine is copied or the CLI is extracted.
	gate := action.Runs.Steps[0]
	require.Empty(t, gate.If)
	require.Equal(t, `/bin/bash -p "$GITHUB_ACTION_PATH/../../../scripts/ci/canonical-consumer.sh" gate`, gate.Run)
	require.Equal(t, "${{ inputs.forge-ci-repository }}", gate.Env["ENGINE_REPOSITORY"])
	require.Equal(t, "${{ inputs.forge-ci-sha }}", gate.Env["ENGINE_COMMIT"])
	require.Equal(t, "${{ inputs.runtime-image }}", gate.Env["RUNTIME_IMAGE"])

	// The image step prepares, reads the file out of the admitted image and
	// verifies it, in that order and from the retained engine.
	image := action.Runs.Steps[1]
	require.Empty(t, image.If)
	require.Equal(t, map[string]string{"TOOL_PROFILE": "${{ inputs.tool-profile }}"}, image.Env)

	prepare, extract, receive := strings.Index(image.Run, " image-prepare"), strings.Index(image.Run, " image-extract"), strings.Index(image.Run, " image-receive")
	require.True(t, prepare >= 0 && prepare < extract && extract < receive, image.Run)
	require.Equal(t, 2, strings.Count(image.Run, `"$RUNNER_TEMP/forge-ci-approved-engine/scripts/ci/canonical-consumer.sh"`))
	require.Equal(t, "${{ steps.image.outputs.verified }}", action.Outputs["verified"].Value)
}

type canonicalConsumerWorkflow struct {
	Permissions map[string]string `yaml:"permissions"`
	On          struct {
		Call struct {
			Inputs  map[string]any `yaml:"inputs"`
			Secrets map[string]any `yaml:"secrets"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Jobs map[string]struct {
		If          string            `yaml:"if"`
		Needs       []string          `yaml:"needs"`
		Permissions map[string]string `yaml:"permissions"`
		Secrets     map[string]string `yaml:"secrets"`
		Env         map[string]string `yaml:"env"`
		With        map[string]any    `yaml:"with"`
		Container   struct {
			Image string `yaml:"image"`
		} `yaml:"container"`
		Steps []canonicalConsumerStep `yaml:"steps"`
	} `yaml:"jobs"`
}

func readCanonicalConsumerWorkflow(t *testing.T, file string) canonicalConsumerWorkflow {
	t.Helper()

	var workflow canonicalConsumerWorkflow
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/"+file), &workflow))

	return workflow
}

func TestWorkflowGuard_CanonicalConsumerWorkflowGraph(t *testing.T) {
	t.Parallel()

	for file, jobs := range map[string][]string{
		"release-orchestrator.yml":          {"parse-config", "prepare-version-files", "version-bump", "validate-release-tag", "release-summary"},
		"release-create-github.yml":         {"sign-release-gpg", "create-release"},
		"base-image-lifecycle.yml":          {"build"},
		"snapshot-images.yml":               {"build"},
		"release-snapshot-orchestrator.yml": {"setup-snapshot", "snapshot-release-summary"},
		"pullrequest-orchestrator.yml":      {"compose-pr-plan", "summarize-quality-stage"},
		"lint-nanolinter.yml":               {"nanolinter-lint"},
		"lint-megalinter.yml":               {"megalinter-lint"},
	} {
		workflow := readCanonicalConsumerWorkflow(t, file)
		for _, name := range jobs {
			job := workflow.Jobs[name]
			require.GreaterOrEqual(t, len(job.Steps), 3)

			offset := 0
			if file == "release-orchestrator.yml" && (name == "parse-config" || name == "validate-release-tag") {
				offset = 1

				require.Equal(t, "Require original immutable request source", job.Steps[0].Name)
				require.Empty(t, job.Steps[0].Uses)
			}

			// The lint image is refused as a tag before anything is fetched,
			// followed by the inline bootstrap pin resolution; neither runs the engine.
			inlineBootstrap := false

			if file == "lint-nanolinter.yml" || file == "lint-megalinter.yml" {
				offset = 2
				inlineBootstrap = true

				require.Contains(t, job.Steps[0].Name, "image digest")
				require.Contains(t, job.Steps[0].Run, "@sha256:[0-9a-f]{64}$")
				require.Empty(t, job.Steps[0].Uses)
				require.Equal(t, "resolve-bootstrap", job.Steps[1].ID)
				require.Empty(t, job.Steps[1].Uses)
			}

			if file == "release-create-github.yml" {
				offset = 2

				require.Equal(t, "Require original immutable request source", job.Steps[0].Name)
				require.Empty(t, job.Steps[0].Uses)
				require.Equal(t, "Harden GitHub runner", job.Steps[1].Name)
			}

			// The engine checkout, then the action whose first step is the
			// one admission of the delivery context.
			checkout, receive := job.Steps[offset], job.Steps[offset+1]
			wantSHA := "${{ needs.resolve-bootstrap.outputs.forge-ci-sha }}"
			wantRepo := "${{ needs.resolve-bootstrap.outputs.forge-ci-repository }}"

			if inlineBootstrap {
				wantSHA = "${{ steps.resolve-bootstrap.outputs.forge-ci-sha }}"
				wantRepo = "${{ steps.resolve-bootstrap.outputs.forge-ci-repository }}"
			}

			require.Equal(t, wantSHA, checkout.With["ref"])
			require.Equal(t, wantRepo, checkout.With["repository"])
			require.Equal(t, false, checkout.With["persist-credentials"])
			require.Equal(t, "./_forge_ci_bootstrap/.github/actions/consume-canonical-cli", receive.Uses)
			require.Equal(t, "canonical-bootstrap", receive.ID)
			require.Equal(t, wantSHA, receive.With["forge-ci-sha"])
			require.Equal(t, wantRepo, receive.With["forge-ci-repository"])
			require.NotEmpty(t, receive.With["runtime-image"])
			require.NotContains(t, receive.With, "canonical-delivery-json")
			require.NotContains(t, receive.With, "source")

			for _, step := range job.Steps[offset : offset+2] {
				require.Empty(t, step.If, "%s/%s consumes the canonical CLI unconditionally", file, name)

				require.NotContains(t, step.Run, "forge-ci ")

				for _, value := range step.Env {
					require.NotContains(t, value, "secrets.")
				}
			}

			for _, value := range job.Env {
				require.NotContains(t, value, "secrets.")
			}

			for _, step := range job.Steps[offset+2:] {
				if strings.Contains(step.If, "always()") && strings.Contains(step.Run, "forge-ci") {
					require.Contains(t, step.If, "steps.canonical-bootstrap.outputs.verified == 'true'")
				}

				require.NotEqual(t, "Install forge-ci binary", step.Name, "no host installer beside a canonical receiver")
				require.NotContains(t, step.Run, "install-forge-ci.sh")
			}
		}
	}

	root := readCanonicalConsumerWorkflow(t, "release-orchestrator.yml")
	require.NotContains(t, root.Jobs, "canonical-cli")
	require.NotContains(t, root.On.Call.Inputs, "forge-ci-source")
	require.NotContains(t, root.On.Call.Inputs, "canonical-builder-image")

	for _, input := range []string{"runtime-image"} {
		spec, _ := root.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "%s is an administrator pin the route admits, not a resolved default", input)
	}

	require.Contains(t, root.Jobs["create-release"].If, "!failure() && !cancelled()")

	for _, dep := range []string{"resolve-bootstrap", "parse-config", "version-bump", "validate-release-tag"} {
		require.Contains(t, root.Jobs["create-release"].If, "needs."+dep+".result == 'success'", "create-release must require direct dependency %s", dep)
	}

	snapshot := readCanonicalConsumerWorkflow(t, "release-snapshot-orchestrator.yml")
	require.NotContains(t, snapshot.Jobs, "canonical-cli")
	require.NotContains(t, snapshot.On.Call.Inputs, "forge-ci-source")
	require.NotContains(t, snapshot.On.Call.Inputs, "canonical-builder-image")

	for _, input := range []string{"runtime-image"} {
		spec, _ := snapshot.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "snapshot route: %s is an administrator pin", input)
	}

	pr := readCanonicalConsumerWorkflow(t, "pullrequest-orchestrator.yml")
	require.NotContains(t, pr.Jobs, "canonical-cli")
	require.NotContains(t, pr.On.Call.Inputs, "forge-ci-source")
	require.NotContains(t, pr.On.Call.Inputs, "canonical-builder-image")

	for _, input := range []string{"runtime-image"} {
		spec, _ := pr.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "pull-request route: %s is an administrator pin", input)
	}

	require.Contains(t, pr.Jobs["nanolinter"].If, "needs.compose-pr-plan.result == 'success'")
	require.Contains(t, pr.Jobs["megalinter"].If, "needs.compose-pr-plan.result == 'success'")

	// The lint workflows run on the runner and are callable on their own, so
	// each resolves the engine from its own pin; no caller names it.
	for _, lint := range []string{"nanolinter", "megalinter"} {
		require.NotContains(t, pr.Jobs[lint].With, "forge-ci-repository")
		require.Equal(t, "${{ inputs['runtime-image'] }}", pr.Jobs[lint].With["runtime-image"], lint)

		callee := readCanonicalConsumerWorkflow(t, "lint-"+lint+".yml")
		require.NotContains(t, callee.Jobs, "resolve-bootstrap")
		require.Equal(t, "${{ steps.resolve-bootstrap.outputs.forge-ci-repository }}", callee.Jobs[lint+"-lint"].Steps[consumeIndex(t, callee.Jobs[lint+"-lint"].Steps)].With["forge-ci-repository"])
		require.NotContains(t, callee.On.Call.Inputs, "forge-ci-repository")
	}
}

func TestPullRequest_ReportsFromOneVerifiedJob(t *testing.T) {
	t.Parallel()

	root := reporoot.ReadFile(t, ".github/workflows/pullrequest-orchestrator.yml")
	require.NotContains(t, string(root), "forge-ci artifact download --name ci-results-pr-quality")

	stage := readCanonicalConsumerWorkflow(t, "pullrequest-orchestrator.yml")
	require.NotContains(t, stage.Jobs, "quality-status")
	require.NotContains(t, stage.Jobs, "restricted-profile")
	report := stage.Jobs["summarize-quality-stage"]
	require.ElementsMatch(t, []string{"resolve-bootstrap", "compose-pr-plan", "nanolinter", "megalinter", "swift"}, report.Needs)
	require.Contains(t, report.If, "!cancelled()", "report after a failed check, not after cancellation")
	require.Empty(t, report.Secrets)
	require.Len(t, report.Steps, 9)
	require.Equal(t, "forge-ci report stage-result", report.Steps[2].Run)

	// The commit list needs the change's history and nothing else of it: no
	// file is checked out, no credential stays, and a failed fetch only
	// leaves the list out.
	history := report.Steps[3]
	require.True(t, strings.HasPrefix(history.Uses, "actions/checkout@"))
	require.Equal(t, "_pr_history", history.With["path"])
	require.Equal(t, false, history.With["persist-credentials"])
	require.Equal(t, ".forge-ci-history-only", history.With["sparse-checkout"])
	require.Contains(t, history.If, "steps.canonical-bootstrap.outputs.verified == 'true'", "after the engine, never before it")
	require.Empty(t, history.Run)

	// Restricted job profile reads the change into src/ after the engine is
	// verified; nothing from src/ executes.
	srcCheckout := report.Steps[4]
	require.True(t, strings.HasPrefix(srcCheckout.Uses, "actions/checkout@"))
	require.Equal(t, "src", srcCheckout.With["path"])
	require.Equal(t, false, srcCheckout.With["persist-credentials"])
	require.Contains(t, srcCheckout.If, "steps.canonical-bootstrap.outputs.verified == 'true'", "after the engine, never before it")

	profileCheck := report.Steps[5]
	require.Equal(t, "forge-ci validate restricted-profile --enforce restricted-profile=\"$ADMIN_RESTRICTED_PROFILE\" --root src", profileCheck.Run)
	require.Equal(t, "${{ inputs['enforce-restricted-profile'] }}", profileCheck.Env["ADMIN_RESTRICTED_PROFILE"])
	require.Contains(t, profileCheck.If, "steps.canonical-bootstrap.outputs.verified == 'true'")

	profile := report.Steps[6]
	require.Equal(t, "${{ steps.profile.outputs.restricted-profile-result || 'not reported' }}", profile.Env["PROFILE_REPORT"])
	require.Contains(t, profile.If, "steps.canonical-bootstrap.outputs.verified == 'true'")
	require.Contains(t, profile.Run, "$GITHUB_STEP_SUMMARY")
	require.Equal(t, "forge-ci report pr", report.Steps[7].Run)
	require.Equal(t, "_pr_history", report.Steps[7].Env["PR_COMMITS_CHECKOUT"])
	require.Contains(t, report.Steps[7].Env["QUALITY_STAGE_RESULT_PATH"], ".ci-results/pr-quality-result.json")
	require.Contains(t, report.Steps[7].If, "steps.summary.outcome == 'failure'")
	require.Contains(t, report.Steps[7].If, "steps.canonical-bootstrap.outputs.verified == 'true'")
	require.Contains(t, report.Steps[8].If, "steps.summary.outcome == 'success'")
	require.Equal(t, "ci-results-pr-quality", report.Steps[8].With["name"])
}

func TestReleaseAcquisition_SeparatesSourceFromProducerInventory(t *testing.T) {
	t.Parallel()
	workflow := readCanonicalConsumerWorkflow(t, "release-create-github.yml")
	steps := workflow.Jobs["assemble-release"].Steps

	indices := map[string]int{}
	for index, step := range steps {
		indices[step.Name] = index
		require.NotEqual(t, "forge-ci release attachments plan", step.Run, "no source-resident implicit binary attachments")
	}

	acquire := steps[indices["Download planned release artifacts"]]
	require.Equal(t, "acquisition", acquire.ID)
	require.Equal(t, "forge-ci release download-artifacts --isolated", acquire.Run)

	for _, name := range []string{"Generate CISA-layer SBOMs", "Assemble release files"} {
		require.Greater(t, indices[name], indices[acquire.Name])
		require.Equal(t, "${{ steps.acquisition.outputs.acquisition-dir }}", steps[indices[name]].Env["ACQUISITION_DIR"])
	}

	require.Equal(t, "${{ inputs['attach-artifacts'] }}\n${{ inputs['image-publication-artifact'] != '' && '.forge-ci/image-provenance.intoto.json' || '' }}", steps[indices["Assemble release files"]].Env["ATTACH_ARTIFACTS"])
	imageEvidence := indices["Verify image publication and generate release image subjects"]
	require.Less(t, imageEvidence, indices["Assemble release files"])
	require.Contains(t, steps[imageEvidence].Run, `--expected-digest "$DIGEST"`)
	require.Contains(t, steps[imageEvidence].Run, "--image-ledger image-evidence/dist/release-images.json")
	// Changelog and git metadata remain source-owned, never producer-inventory hints.
	require.Equal(t, "forge-ci artifact download --name release-changelog --dir .", steps[indices["Download Release Changelog"]].Run)
	require.Contains(t, steps[indices["Set deterministic release epoch"]].Run, "git rev-parse")
}

func TestCanonicalConsumerContext_RefusesBeforeInertEffect(t *testing.T) {
	t.Parallel()

	for field, values := range map[string][]string{"": {""}, "GITHUB_RUN_ID": {"", "0"}, "GITHUB_RUN_ATTEMPT": {"", "0", "18446744073709551617"}, "ENGINE_COMMIT": {"short"}, "ENGINE_REPOSITORY": {""}, "RUNTIME_IMAGE": {"sdk:latest"}, "GITHUB_SERVER_URL": {"http://approved.invalid"}} {
		for _, value := range values {
			t.Run(field+"/"+value, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()

				env := canonicalConsumerContextEnv(dir)
				if field != "" {
					env[field] = value
				}

				out, err := runCanonicalGate(t, dir, env)
				if field == "" {
					require.NoError(t, err, string(out))
					require.FileExists(t, filepath.Join(dir, "effect"))
				} else {
					require.Error(t, err)
					// A refusal says what it expected and what to do next.
					require.Contains(t, string(out), "ERROR: expected ")
					require.Contains(t, string(out), "; ")
					require.NoFileExists(t, filepath.Join(dir, "effect"))
					require.NoFileExists(t, filepath.Join(dir, "environment"))
				}

				require.NoFileExists(t, filepath.Join(dir, "forbidden"))
			})
		}
	}
}

// runCanonicalGate runs the action's gate, the shipped script, and leaves an
// effect only when it admits the context.
func runCanonicalGate(t *testing.T, dir string, env map[string]string) ([]byte, error) {
	t.Helper()

	bash := testBash(t)
	script := filepath.Join(reporoot.Path(t), "scripts/ci/canonical-consumer.sh")
	cmd := exec.CommandContext(t.Context(), bash, "-c", `"$1" -p "$2" gate && printf private > effect`, "gate", bash, script)

	cmd.Dir = dir
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	return cmd.CombinedOutput()
}

// TestLintGate_RefusesAnUnapprovedIdentity: the gate checks the engine
// repository and commit a caller passed, whichever source the CLI comes from.
func TestLintGate_RefusesAnUnapprovedIdentity(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]map[string]string{
		"image":          {},
		"no repository":  {"ENGINE_REPOSITORY": ""},
		"no owner":       {"ENGINE_REPOSITORY": "engine"},
		"parent segment": {"ENGINE_REPOSITORY": "approved/.."},
		"parent owner":   {"ENGINE_REPOSITORY": "../engine"},
		"three segments": {"ENGINE_REPOSITORY": "approved/engine/extra"},
		"short commit":   {"ENGINE_COMMIT": "aaaaaaa"},
		"image by tag":   {"RUNTIME_IMAGE": "registry.invalid/tools:latest"},
		"plain origin":   {"GITHUB_SERVER_URL": "http://approved.invalid"},
		"split value":    {"ENGINE_COMMIT": strings.Repeat("a", 40) + "\nPATH=/tmp"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			env := canonicalConsumerContextEnv(dir)
			maps.Copy(env, change)

			out, err := runCanonicalGate(t, dir, env)
			if name == "image" {
				require.NoError(t, err, string(out))
				require.FileExists(t, filepath.Join(dir, "effect"))

				return
			}

			require.Error(t, err)
			require.NoFileExists(t, filepath.Join(dir, "effect"))
			require.NoFileExists(t, filepath.Join(dir, "environment"))
		})
	}
}

func canonicalConsumerContextEnv(dir string) map[string]string {
	commit := strings.Repeat("a", 40)

	return map[string]string{
		"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "2", "GITHUB_SERVER_URL": "https://approved.invalid",
		"GITHUB_ENV":        filepath.Join(dir, "environment"),
		"ENGINE_REPOSITORY": "approved/engine",
		"ENGINE_COMMIT":     commit,
		"RUNTIME_IMAGE":     "registry.invalid/tools@sha256:" + strings.Repeat("c", 64),
	}
}

// consumeIndex is the step that runs the canonical consumer action.
func consumeIndex(t *testing.T, steps []canonicalConsumerStep) int {
	t.Helper()

	for index := range steps {
		if strings.HasSuffix(steps[index].Uses, "/consume-canonical-cli") {
			return index
		}
	}

	t.Fatal("no consumer step")

	return -1
}
