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

	require.Contains(t, documents, "canonical-cli-bootstrap.yml", "the actual integrated dependency is mandatory")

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
	require.Len(t, action.Runs.Steps, 7)

	// The one admission of the delivery context runs first, for either
	// source, before the engine is copied or anything is fetched.
	gate := action.Runs.Steps[0]
	require.Empty(t, gate.If)
	require.Equal(t, `/bin/bash -p "$GITHUB_ACTION_PATH/../../../scripts/ci/canonical-consumer.sh" gate`, gate.Run)
	require.Equal(t, "${{ inputs.source }}", gate.Env["FORGE_CI_SOURCE"])
	require.Equal(t, "${{ inputs.forge-ci-sha }}", gate.Env["ENGINE_COMMIT"])
	require.Equal(t, "${{ fromJSON(inputs.canonical-delivery-json || '{}').result }}", gate.Env["CANONICAL_PRODUCER_RESULT"])

	steps := action.Runs.Steps[1:]
	require.Contains(t, steps[0].Run, " prepare")
	require.Contains(t, steps[1].Run, "gh api")
	require.Equal(t, map[string]string{"GH_TOKEN": "${{ github.token }}", "TOOL_PROFILE": "${{ inputs.tool-profile }}"}, steps[1].Env)
	require.Contains(t, steps[2].Run, " admit")
	require.Equal(t, "actions/download-artifact@3e5f45b2cfb9172054b4087a40e8e0b5a5461e7c", steps[3].Uses)
	require.Equal(t, "${{ env.PRODUCER_ARTIFACT_ID }}", steps[3].With["artifact-ids"])
	require.NotContains(t, steps[3].With, "name")
	require.NotContains(t, steps[3].With, "github-token")
	require.Contains(t, steps[4].Run, " receive")

	// The run's own build is the path unless the caller names the image: an
	// unknown source takes it, and it refuses without its producer context.
	for _, step := range steps[:5] {
		require.Equal(t, "${{ inputs.source != 'image' }}", step.If)
	}

	// The image source prepares, reads the file out of the admitted image and
	// verifies it, in that order and from the retained engine.
	image := steps[5]
	require.Equal(t, "${{ inputs.source == 'image' }}", image.If)
	require.Equal(t, map[string]string{"TOOL_PROFILE": "${{ inputs.tool-profile }}"}, image.Env)

	prepare, extract, receive := strings.Index(image.Run, " image-prepare"), strings.Index(image.Run, " image-extract"), strings.Index(image.Run, " image-receive")
	require.True(t, prepare >= 0 && prepare < extract && extract < receive, image.Run)
	require.Equal(t, 2, strings.Count(image.Run, `"$RUNNER_TEMP/forge-ci-approved-engine/scripts/ci/canonical-consumer.sh"`))
	require.Equal(t, "${{ steps.receive.outputs.verified || steps.image.outputs.verified }}", action.Outputs["verified"].Value)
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
		If          string                  `yaml:"if"`
		Needs       []string                `yaml:"needs"`
		Permissions map[string]string       `yaml:"permissions"`
		Secrets     map[string]string       `yaml:"secrets"`
		Env         map[string]string       `yaml:"env"`
		With        map[string]any          `yaml:"with"`
		Steps       []canonicalConsumerStep `yaml:"steps"`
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
		"release-orchestrator.yml":          {"parse-config", "validate-release-tag", "release-summary"},
		"release-prepare-stage.yml":         {"prepare-version-files", "version-bump", "summarize-prepare-stage"},
		"release-create-github.yml":         {"sign-release-gpg", "create-release"},
		"base-image-lifecycle.yml":          {"build"},
		"snapshot-images.yml":               {"build"},
		"release-snapshot-orchestrator.yml": {"setup-snapshot", "snapshot-release-summary"},
		"pullrequest-orchestrator.yml":      {"compose-pr-plan"},
		"pullrequest-quality-stage.yml":     {"summarize-quality-stage"},
		"lint-nanolinter.yml":               {"nanolinter-lint"},
		"lint-megalinter.yml":               {"megalinter-lint"},
	} {
		workflow := readCanonicalConsumerWorkflow(t, file)
		for _, name := range jobs {
			job := workflow.Jobs[name]
			require.Equal(t, "read", job.Permissions["actions"], file+name)
			require.GreaterOrEqual(t, len(job.Steps), 3)

			offset := 0
			if file == "release-orchestrator.yml" && (name == "parse-config" || name == "validate-release-tag") {
				offset = 1

				require.Equal(t, "Require original immutable request source", job.Steps[0].Name)
				require.Empty(t, job.Steps[0].Uses)
			}

			// The lint image is refused as a tag before anything is fetched,
			// the canonical receive included; the step runs no engine.
			if file == "lint-nanolinter.yml" || file == "lint-megalinter.yml" {
				offset = 1

				require.Contains(t, job.Steps[0].Name, "image digest")
				require.Contains(t, job.Steps[0].Run, "@sha256:[0-9a-f]{64}$")
				require.Empty(t, job.Steps[0].Uses)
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
			require.Equal(t, "${{ needs.resolve-bootstrap.outputs.forge-ci-sha }}", checkout.With["ref"])
			require.Equal(t, "${{ needs.resolve-bootstrap.outputs.forge-ci-repository }}", checkout.With["repository"])
			require.Equal(t, false, checkout.With["persist-credentials"])
			require.Equal(t, "./_forge_ci_bootstrap/.github/actions/consume-canonical-cli", receive.Uses)
			require.Equal(t, "canonical-bootstrap", receive.ID)
			require.Equal(t, "${{ needs.resolve-bootstrap.outputs.forge-ci-sha }}", receive.With["forge-ci-sha"])
			require.Equal(t, "${{ needs.resolve-bootstrap.outputs.forge-ci-repository }}", receive.With["forge-ci-repository"])
			require.NotEmpty(t, receive.With["runtime-image"])
			require.NotEmpty(t, receive.With["canonical-delivery-json"])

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
	require.Contains(t, root.Jobs["parse-config"].Steps[2].With["canonical-delivery-json"], "${{ toJSON(needs.canonical-cli.outputs.artifact-id) }}")

	for _, caller := range []string{"execute-prepare-stage", "execute-publish-stage", "sign-images", "promote-images", "create-release"} {
		require.Contains(t, root.Jobs[caller].Needs, "canonical-cli")
		require.Contains(t, root.Jobs[caller].With["canonical-delivery-json"], `"result":${{ toJSON(needs.canonical-cli.result) }}`)
		require.Equal(t, "${{ inputs['forge-ci-source'] }}", root.Jobs[caller].With["forge-ci-source"], caller)
	}

	for _, input := range []string{"runtime-image"} {
		spec, _ := root.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "%s is an administrator pin the route admits, not a resolved default", input)
	}

	releaseSource, _ := root.On.Call.Inputs["forge-ci-source"].(map[string]any)
	require.Equal(t, "image", releaseSource["default"])
	require.Equal(t, "${{ inputs['forge-ci-source'] == 'build' }}", root.Jobs["canonical-cli"].If)
	require.Contains(t, root.Jobs["parse-config"].If, "needs.canonical-cli.result == 'skipped'")
	require.Contains(t, root.Jobs["validate-prerequisites"].If, "needs.canonical-cli.result == 'skipped'")
	require.Contains(t, root.Jobs["create-release"].If, "needs.canonical-cli.result == 'skipped'")
	require.Contains(t, root.Jobs["create-release"].If, "!failure() && !cancelled()")
	for _, dep := range []string{"resolve-bootstrap", "parse-config", "execute-prepare-stage", "validate-release-tag", "execute-publish-stage"} {
		require.Contains(t, root.Jobs["create-release"].If, "needs."+dep+".result == 'success'", "create-release must require direct dependency %s", dep)
	}

	releaseBuilder, _ := root.On.Call.Inputs["canonical-builder-image"].(map[string]any)
	require.Equal(t, false, releaseBuilder["required"])
	require.Empty(t, releaseBuilder["default"], "no builder image is resolved for a caller that names none")

	// The snapshot route admits the same pins and forwards the delivery to
	// the image workflow, whose host build legs receive it.
	snapshot := readCanonicalConsumerWorkflow(t, "release-snapshot-orchestrator.yml")
	require.Contains(t, snapshot.Jobs["execute-snapshot-images"].Needs, "canonical-cli")
	require.Contains(t, snapshot.Jobs["execute-snapshot-images"].With["canonical-delivery-json"], `"result":${{ toJSON(needs.canonical-cli.result) }}`)
	require.Contains(t, snapshot.Jobs["execute-snapshot-images"].With["canonical-delivery-json"], "${{ toJSON(needs.canonical-cli.outputs.artifact-id) }}")
	require.Equal(t, "${{ inputs['forge-ci-source'] }}", snapshot.Jobs["execute-snapshot-images"].With["forge-ci-source"])

	for _, input := range []string{"runtime-image"} {
		spec, _ := snapshot.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "snapshot route: %s is an administrator pin", input)
	}

	snapshotSource, _ := snapshot.On.Call.Inputs["forge-ci-source"].(map[string]any)
	require.Equal(t, "image", snapshotSource["default"])
	require.Equal(t, "${{ inputs['forge-ci-source'] == 'build' }}", snapshot.Jobs["canonical-cli"].If)
	require.Contains(t, snapshot.Jobs["setup-snapshot"].If, "needs.canonical-cli.result == 'skipped'")

	snapshotBuilder, _ := snapshot.On.Call.Inputs["canonical-builder-image"].(map[string]any)
	require.Equal(t, false, snapshotBuilder["required"])
	require.Empty(t, snapshotBuilder["default"], "no builder image is resolved for a caller that names none")

	// The pull-request route admits the same pins; the quality stage relays
	// the delivery to the lint jobs, which run on the runner and receive it.
	pr := readCanonicalConsumerWorkflow(t, "pullrequest-orchestrator.yml")
	require.Contains(t, pr.Jobs["execute-quality-stage"].Needs, "canonical-cli")
	require.Contains(t, pr.Jobs["execute-quality-stage"].With["canonical-delivery-json"], `"result":${{ toJSON(needs.canonical-cli.result) }}`)
	require.Contains(t, pr.Jobs["execute-quality-stage"].With["canonical-delivery-json"], "${{ toJSON(needs.canonical-cli.outputs.artifact-id) }}")

	for _, input := range []string{"runtime-image"} {
		spec, _ := pr.On.Call.Inputs[input].(map[string]any)
		require.Equal(t, true, spec["required"], "pull-request route: %s is an administrator pin", input)
	}

	// A pull request takes the CLI its pinned runtime image carries unless
	// the caller asks for a build, and only a build needs the builder image.
	source, _ := pr.On.Call.Inputs["forge-ci-source"].(map[string]any)
	require.Equal(t, "image", source["default"])
	require.Equal(t, "${{ inputs['forge-ci-source'] == 'build' }}", pr.Jobs["canonical-cli"].If)
	require.Equal(t, "${{ inputs['forge-ci-source'] }}", pr.Jobs["execute-quality-stage"].With["forge-ci-source"])

	// A skipped build still starts the plan job, whose gate refuses an
	// unknown source; a failed or cancelled build stops both later jobs.
	require.Equal(t, "${{ !failure() && !cancelled() && (needs.canonical-cli.result == 'success' || needs.canonical-cli.result == 'skipped') }}", pr.Jobs["compose-pr-plan"].If)
	require.Equal(t, "${{ !failure() && !cancelled() && needs.compose-pr-plan.result == 'success' }}", pr.Jobs["execute-quality-stage"].If)

	// Every job of the PR, release and snapshot routes that runs the CLI
	// states the source to the action, whose gate keeps the build's producer
	// checks for anything but the image.
	for file, jobs := range map[string][]string{
		"pullrequest-orchestrator.yml":      {"compose-pr-plan"},
		"pullrequest-quality-stage.yml":     {"summarize-quality-stage"},
		"lint-nanolinter.yml":               {"nanolinter-lint"},
		"lint-megalinter.yml":               {"megalinter-lint"},
		"release-orchestrator.yml":          {"parse-config", "validate-release-tag", "release-summary"},
		"release-prepare-stage.yml":         {"prepare-version-files", "version-bump", "summarize-prepare-stage"},
		"release-images-build.yml":          {"build", "publish", "public-sbom"},
		"release-images-sign.yml":           {"sign", "checkpoint"},
		"release-images-promote.yml":        {"promote"},
		"release-create-github.yml":         {"sign-release-gpg", "create-release"},
		"release-snapshot-orchestrator.yml": {"setup-snapshot", "snapshot-release-summary"},
		"snapshot-images.yml":               {"build"},
	} {
		var wf struct {
			Jobs map[string]struct {
				Steps []canonicalConsumerStep `yaml:"steps"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".github/workflows/"+file), &wf), file)
		for _, job := range jobs {
			steps := wf.Jobs[job].Steps
			consume := steps[consumeIndex(t, steps)]
			require.Equal(t, "${{ inputs['forge-ci-source'] }}", consume.With["source"], "%s %s", file, job)
		}
	}

	publishStage := readCanonicalConsumerWorkflow(t, "release-publish-stage.yml")
	require.Equal(t, "${{ inputs['forge-ci-source'] }}", publishStage.Jobs["containers"].With["forge-ci-source"])

	// The lint workflows run on the runner and are callable on their own, so
	// each resolves the engine from its own pin; no caller names it.
	stage := readCanonicalConsumerWorkflow(t, "pullrequest-quality-stage.yml")

	for _, lint := range []string{"nanolinter", "megalinter"} {
		require.NotContains(t, stage.Jobs[lint].With, "forge-ci-repository")

		callee := readCanonicalConsumerWorkflow(t, "lint-"+lint+".yml")
		require.Contains(t, callee.Jobs, "resolve-bootstrap")
		require.Equal(t, "${{ needs.resolve-bootstrap.outputs.forge-ci-repository }}", callee.Jobs[lint+"-lint"].Steps[consumeIndex(t, callee.Jobs[lint+"-lint"].Steps)].With["forge-ci-repository"])
		require.NotContains(t, callee.On.Call.Inputs, "forge-ci-repository")
	}

	builder, _ := pr.On.Call.Inputs["canonical-builder-image"].(map[string]any)
	require.Equal(t, false, builder["required"])
	require.Empty(t, builder["default"], "no builder image is resolved for a caller that names none")

	quality := readCanonicalConsumerWorkflow(t, "pullrequest-quality-stage.yml")
	for _, lint := range []string{"nanolinter", "megalinter"} {
		require.Equal(t, "${{ inputs['canonical-delivery-json'] }}", quality.Jobs[lint].With["canonical-delivery-json"], lint)
		require.Equal(t, "${{ inputs['runtime-image'] }}", quality.Jobs[lint].With["runtime-image"], lint)
	}
}

func TestPullRequest_ReportsFromOneVerifiedJob(t *testing.T) {
	t.Parallel()

	root := reporoot.ReadFile(t, ".github/workflows/pullrequest-orchestrator.yml")
	require.NotContains(t, string(root), "forge-ci artifact download --name ci-results-pr-quality")
	require.NotContains(t, string(root), "forge-ci report pr")

	stage := readCanonicalConsumerWorkflow(t, "pullrequest-quality-stage.yml")
	require.NotContains(t, stage.Jobs, "quality-status")
	require.NotContains(t, stage.Jobs, "restricted-profile")
	report := stage.Jobs["summarize-quality-stage"]
	require.ElementsMatch(t, []string{"resolve-bootstrap", "nanolinter", "megalinter", "swift"}, report.Needs)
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

	for field, values := range map[string][]string{"": {""}, "CANONICAL_PRODUCER_RESULT": {"", "failure", "skipped", "cancelled"}, "PRODUCER_RUN_ID": {"", "122"}, "PRODUCER_RUN_ATTEMPT": {"", "0", "1", "3", "18446744073709551617"}, "PRODUCER_ARTIFACT_ID": {"", "0", "$(touch forbidden)"}, "PRODUCER_ARTIFACT_NAME": {"foreign"}, "PRODUCER_ENGINE_COMMIT": {strings.Repeat("b", 40)}, "ENGINE_COMMIT": {"short"}, "ENGINE_REPOSITORY": {""}, "RUNTIME_IMAGE": {"sdk:latest"}, "FORGE_CI_SOURCE": {"", "images"}} {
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

	script := filepath.Join(reporoot.Path(t), "scripts/ci/canonical-consumer.sh")
	cmd := exec.CommandContext(t.Context(), testBash(t), "-c", `/bin/bash -p "$1" gate && printf private > effect`, "gate", script)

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
		"build":          {"FORGE_CI_SOURCE": "build"},
		"unknown source": {"FORGE_CI_SOURCE": "images"},
		"no source":      {"FORGE_CI_SOURCE": ""},
		"failed build":   {"FORGE_CI_SOURCE": "build", "CANONICAL_PRODUCER_RESULT": "failure"},
		"no repository":  {"ENGINE_REPOSITORY": ""},
		"no owner":       {"ENGINE_REPOSITORY": "engine"},
		"parent segment": {"ENGINE_REPOSITORY": "approved/.."},
		"parent owner":   {"ENGINE_REPOSITORY": "../engine"},
		"three segments": {"ENGINE_REPOSITORY": "approved/engine/extra"},
		"short commit":   {"ENGINE_COMMIT": "aaaaaaa"},
		"image by tag":   {"RUNTIME_IMAGE": "registry.invalid/tools:latest"},
		"plain origin":   {"GITHUB_SERVER_URL": "http://approved.invalid"},
		"split value":    {"PRODUCER_RUN_ID": "1\nPATH=/tmp"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			env := canonicalConsumerContextEnv(dir)
			env["FORGE_CI_SOURCE"] = "image"

			// The image source has no producer in the run.
			if change["FORGE_CI_SOURCE"] != "build" {
				for _, producer := range []string{"CANONICAL_PRODUCER_RESULT", "PRODUCER_RUN_ID", "PRODUCER_RUN_ATTEMPT", "PRODUCER_ARTIFACT_ID", "PRODUCER_ARTIFACT_NAME", "PRODUCER_ENGINE_REPOSITORY", "PRODUCER_ENGINE_COMMIT"} {
					env[producer] = ""
				}
			}

			maps.Copy(env, change)

			out, err := runCanonicalGate(t, dir, env)
			if name == "image" || name == "build" {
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
		"FORGE_CI_SOURCE": "build", "GITHUB_ENV": filepath.Join(dir, "environment"),
		"CANONICAL_PRODUCER_RESULT": "success", "PRODUCER_RUN_ID": "123", "PRODUCER_RUN_ATTEMPT": "2",
		"PRODUCER_ARTIFACT_ID": "456", "PRODUCER_ARTIFACT_NAME": "forge-ci-canonical-linux-123-2-" + commit,
		"ENGINE_REPOSITORY": "approved/engine", "PRODUCER_ENGINE_REPOSITORY": "approved/engine",
		"ENGINE_COMMIT": commit, "PRODUCER_ENGINE_COMMIT": commit,
		"RUNTIME_IMAGE": "registry.invalid/tools@sha256:" + strings.Repeat("c", 64),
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
