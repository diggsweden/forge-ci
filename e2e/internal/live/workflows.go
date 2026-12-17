// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// WorkflowSpec describes the Forge CI consumer workflow and artifact overlays
// stamped onto a fixture directory before pushing to a scratch repository.
type WorkflowSpec struct {
	Forge                 string   // "forgejo", "gitlab", or "github"
	ServerURL             string   // e.g. "https://forgejo.k3s.forgelab" or "https://gitlab.k3s.forgelab"
	Host                  string   // e.g. "forgejo.k3s.forgelab" or "gitlab.k3s.forgelab"
	LayerRepo             string   // e.g. "forgeci/fci-layer-xxxx" or "diggsweden/forge-ci"
	EngineRef             string   // full 40-char commit SHA or ref
	JobImage              string   // digest-pinned job container image (defaults to DefaultGoJobImage)
	RunnerTags            []string // runner labels/tags from labcontract.Endpoint.Runners
	SSHHostKeyFingerprint string   // pinned SHA256:<base64> host key fingerprint from labcontract.Endpoint.SSH
	ProjectType           string   // "go", "maven", "cargo", "npm", or "container"
	ArtifactName          string
	AllowedSigners        string
	SignMethod            string // "sigstore", "kms", or "gpg"
}

// RenderWorkflowOverlays returns the relative-path -> file-content map to
// overlay onto a consumer fixture for a live E2E scenario.
func RenderWorkflowOverlays(spec WorkflowSpec) (map[string]string, error) {
	if spec.LayerRepo == "" || spec.EngineRef == "" {
		return nil, fmt.Errorf("workflow overlays require LayerRepo and EngineRef: %w", ErrMissingInput)
	}

	spec = applyWorkflowDefaults(spec)
	overlays := map[string]string{
		".forge-ci/artifacts.yml": spec.renderArtifactsYAML(),
	}

	if strings.TrimSpace(spec.AllowedSigners) != "" {
		overlays[".forge-ci/allowed_signers"] = spec.AllowedSigners
	}

	if err := addForgeWorkflowOverlays(overlays, spec); err != nil {
		return nil, err
	}

	return overlays, nil
}

func applyWorkflowDefaults(spec WorkflowSpec) WorkflowSpec {
	if spec.SignMethod == "" {
		spec.SignMethod = "sigstore"
	}

	if spec.ArtifactName == "" {
		spec.ArtifactName = "e2e-app"
	}

	if spec.JobImage == "" {
		spec.JobImage = DefaultGoJobImage
	}

	return spec
}

const hostedForge = "github"

func addForgeWorkflowOverlays(overlays map[string]string, spec WorkflowSpec) error {
	switch spec.Forge {
	case "forgejo":
		overlays[".forgejo/workflows/pullrequest.yml"] = renderForgejoPR(spec.ServerURL, spec.LayerRepo, spec.EngineRef, spec.JobImage, spec.RunnerTags, goTestStep, false)
	case hostedForge:
		overlays[".github/workflows/pullrequest.yml"] = renderGitHubPR(spec.LayerRepo, spec.EngineRef)
	case "gitlab":
		overlays[".gitlab-ci.yml"] = renderGitLabCI(spec.ServerURL, spec.Host, spec.LayerRepo, spec.EngineRef, spec.JobImage, spec.RunnerTags)
	default:
		return fmt.Errorf("render overlays for forge %q: %w", spec.Forge, ErrUnsupported)
	}

	return nil
}

func (spec WorkflowSpec) renderArtifactsYAML() string {
	projectType, name, signMethod := spec.ProjectType, spec.ArtifactName, spec.SignMethod
	gitlab := spec.Forge == "gitlab"
	switch projectType {
	case releaseContainer:
		platforms := "linux/amd64,linux/arm64"
		if gitlab {
			platforms = "linux/amd64"
		}

		return fmt.Sprintf(`artifacts:
  - name: %s
    project-type: go
    working-directory: .
    config:
      build-mode: artifact-first
      main-package: .
      platforms: %[3]s
containers:
  - name: %[1]s
    from: [%[1]s]
    container-file: Containerfile
    context: .
    platforms: %[3]s
sign:
  method: %[2]s
git-signing:
  method: ssh
`, name, signMethod, platforms)
	case releaseMaven:
		// GitLab publishes Maven packages through a separate component.
		publish := "    publish-to: [forge-packages]\n"
		if gitlab {
			publish = ""
		}

		return fmt.Sprintf(`artifacts:
  - name: %s
    project-type: maven
    build-type: library
%s    working-directory: .
sign:
  method: %s
git-signing:
  method: ssh
`, name, publish, signMethod)
	default:
		return fmt.Sprintf(`artifacts:
  - name: %s
    project-type: %s
    working-directory: .
sign:
  method: %s
git-signing:
  method: ssh
`, name, projectType, signMethod)
	}
}

const goTestStep = `      - name: Run Go tests
        run: go test ./...`

// ForgejoLintPR uses the layer's lint gate with a mandatory offline Go check.
func ForgejoLintPR(layer PublishedLayer, image string, enforce bool) string {
	step := fmt.Sprintf(`      - uses: %s/%s/.forgejo/actions/lint-nanolinter@%s
        with:
          required-lints: go-vet
          enforce-lint: '%t'
          offline: 'true'`, strings.TrimRight(layer.WebBaseURL, "/"), layer.OwnerRepo, layer.SHA, enforce)

	return renderForgejoPR(layer.WebBaseURL, layer.OwnerRepo, layer.SHA, image, layer.RunnerTags, step, false)
}

// ForgejoBuildPR runs the pinned consumer action, including its enforcement
// policy, and checks both linker stamps before permitting the dependent job.
func ForgejoBuildPR(layer PublishedLayer, image string, enforce bool) string {
	step := fmt.Sprintf(`      - uses: %s/%s/.forgejo/actions/build-go@%s
        with:
          version: 0.0.0-pr
          commit: ${{ forgejo.event.pull_request.head.sha }}
          enable-build-sbom: 'false'
          enforce-application-tests: '%t'
      - name: Verify binary stamps
        env:
          HEAD_SHA: ${{ forgejo.event.pull_request.head.sha }}
        run: test "$(./dist/linux-amd64/e2e-go-cli-linux-amd64)" = "0.0.0-pr ${HEAD_SHA:?}"`,
		strings.TrimRight(layer.WebBaseURL, "/"), layer.OwnerRepo, layer.SHA, enforce)

	return renderForgejoPR(layer.WebBaseURL, layer.OwnerRepo, layer.SHA, image, layer.RunnerTags, step, true)
}

// The scratch repository and final branch names are known only at push time.
// Keep the runner's expected identity independent of the event payload.
func bindForgejoPR(repo Repo, trigger Trigger) Trigger {
	const path = ".forgejo/workflows/pullrequest.yml"
	body, ok := trigger.Overlays[path]
	if !ok {
		return trigger
	}
	trigger.Overlays = maps.Clone(trigger.Overlays)
	trigger.Overlays[path] = strings.NewReplacer(
		"RENDER_PR_REPOSITORY", strconv.Quote(repo.Owner+"/"+repo.Name),
		"RENDER_PR_BASE", strconv.Quote(trigger.BaseBranch),
		"RENDER_PR_HEAD", strconv.Quote(trigger.Branch),
	).Replace(body)

	return trigger
}

func renderForgejoPR(serverURL, layerRepo, ref, jobImage string, runnerTags []string, gate string, isolation bool) string {
	if len(runnerTags) == 0 {
		runnerTags = []string{"restricted-v2"}
	}

	runsOnJSON := marshalStringSlice(runnerTags)

	actionBase := layerRepo
	if serverURL != "" {
		actionBase = strings.TrimRight(serverURL, "/") + "/" + layerRepo
	}

	// Each job has its own checkout. Lint needs the remote-tracking base
	// before it runs, even when enforcement prevents the identity job.
	checkout := fmt.Sprintf(`      - uses: %[1]s/.forgejo/actions/setup-forge-ci@%[2]s
      - uses: %[1]s/.forgejo/actions/checkout-consumer@%[2]s
        with:
          fetch-base: ${{ forgejo.base_ref }}
      - name: Confirm PR revisions
        env:
          BASE_REF: ${{ forgejo.base_ref }}
          EXPECTED_BASE: ${{ forgejo.event.pull_request.base.sha }}
          EXPECTED_HEAD: ${{ forgejo.event.pull_request.head.sha }}
        run: |
          set -eu
          test "$(git rev-parse HEAD)" = "${EXPECTED_HEAD:?}"
          test "$(git rev-parse "refs/remotes/origin/${BASE_REF:?}")" = "${EXPECTED_BASE:?}"`, actionBase, ref)

	body := fmt.Sprintf(`name: Pull Request
on:
  pull_request:
    branches: [main]
env:
  GIT_CONFIG_COUNT: "1"
  GIT_CONFIG_KEY_0: safe.directory
  GIT_CONFIG_VALUE_0: ${{ forgejo.workspace }}
jobs:
  identity:
    name: Verify PR head
    needs: check
    runs-on: %[1]s
    container:
      image: %[2]s
    timeout-minutes: 5
    steps:
%[3]s
      - name: Confirm checked-out change
        env:
          EXPECTED_SERVER: %[5]q
          EXPECTED_REPOSITORY: RENDER_PR_REPOSITORY
          EXPECTED_BASE_REF: RENDER_PR_BASE
          EXPECTED_HEAD_REF: RENDER_PR_HEAD
          OBSERVED_SERVER: ${{ forgejo.server_url }}
          OBSERVED_REPOSITORY: ${{ forgejo.repository }}
          OBSERVED_EVENT: ${{ forgejo.event_name }}
          OBSERVED_BASE_REF: ${{ forgejo.event.pull_request.base.ref }}
          OBSERVED_HEAD_REF: ${{ forgejo.event.pull_request.head.ref }}
          EXPECTED_BASE: ${{ forgejo.event.pull_request.base.sha }}
        run: |
          set -eu
          test "${OBSERVED_SERVER%%/}" = "${EXPECTED_SERVER:?}"
          test "${OBSERVED_REPOSITORY:?}" = "${EXPECTED_REPOSITORY:?}"
          test "${OBSERVED_EVENT:?}" = pull_request
          test "${OBSERVED_BASE_REF:?}" = "${EXPECTED_BASE_REF:?}"
          test "${OBSERVED_HEAD_REF:?}" = "${EXPECTED_HEAD_REF:?}"
          test "$(git rev-parse refs/heads/main)" = "${EXPECTED_BASE:?}"
          expected_canary=$(printf 'consumer head\n' | git hash-object --stdin)
          test "$(git hash-object pr-head.txt)" = "${expected_canary:?}"
          test "$(git diff --name-only "$EXPECTED_BASE" HEAD -- pr-head.txt)" = pr-head.txt
  check:
    name: Quality checks
    env:
      GOCACHE: /tmp/go-cache
      GOMODCACHE: /tmp/go-mod
    runs-on: %[1]s
    container:
      image: %[2]s
    timeout-minutes: 15
    steps:
%[3]s
%[4]s
`, runsOnJSON, jobImage, checkout, gate, strings.TrimRight(serverURL, "/"))
	if isolation {
		body += fmt.Sprintf(`  isolation:
    name: Verify consumer release isolation
    runs-on: %s
    container:
      image: %s
    timeout-minutes: 10
    steps:
%s
      - uses: %s/.forgejo/actions/check-l3-isolation@%s
`, runsOnJSON, jobImage, checkout, actionBase, ref)
	}

	return body
}

func renderGitHubPR(layerRepo, ref string) string {
	return fmt.Sprintf(`name: Pull Request
on:
  pull_request:
jobs:
  pr:
    uses: %s/.github/workflows/pullrequest-orchestrator.yml@%s
    permissions:
      contents: read
      actions: read
      security-events: write
    with:
      runtime-image: ${{ vars.RUNTIME_IMAGE }}
      nanolinter-image: ${{ vars.NANOLINTER_IMAGE }}
    secrets:
      CODE_SCANNING_TOKEN: ${{ secrets.GITHUB_TOKEN }}
`, layerRepo, ref)
}

func renderGitLabCI(serverURL, host, layerRepo, ref, jobImage string, runnerTags []string) string {
	tagsJSON := marshalStringSlice(runnerTags)

	compHost := host
	if compHost == "" {
		compHost = "gitlab.example"
	}

	srvURL := strings.TrimRight(serverURL, "/")
	if srvURL == "" {
		srvURL = "https://" + compHost
	}

	return fmt.Sprintf(`workflow:
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
stages:
  - test

include:
  - component: %s/%s/check@%s
    inputs:
      forge-ci-repository: %s
      server-url: %s
      job-image: %s
      runner-tags: %s
      commands:
        - "GOCACHE=/tmp/go-cache GOMODCACHE=/tmp/go-mod go test ./..."
`, compHost, layerRepo, ref, layerRepo, srvURL, jobImage, tagsJSON)
}

func marshalStringSlice(items []string) string {
	if len(items) == 0 {
		return "[]"
	}

	raw, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}

	return string(raw)
}
