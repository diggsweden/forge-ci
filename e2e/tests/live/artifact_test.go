// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// These jobs have no checkout. Only the provider's artifact transport can
// supply the second workspace with the first job's binary payload.
func TestArtifact_NativeHandoff(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			layer := publishedLayerFor(t, session, d)
			files := handoffWorkflow(layer, d.Name(), handoffImage(t), false)
			live.RunScenario(workContext(t), t, d, live.Scenario{
				Label: "artifact-handoff", FixtureDir: t.TempDir(),
				Trigger: live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "artifact.yml", Overlays: files},
			})
		})
	}
}

func TestForgejoArtifact_RerunAfterInterruption(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		ctx, cancel := context.WithTimeout(workContext(t), 15*time.Minute)
		defer cancel()
		repo := live.NewScratchRepo(ctx, t, d, "rerun", opts)
		trigger := live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "artifact.yml",
			Overlays: handoffWorkflow(layer, d.Name(), handoffImage(t), true)}
		head, err := d.PushTree(ctx, repo, t.TempDir(), trigger)
		if err != nil {
			t.Fatal(err)
		}
		trigger.HeadSHA = head
		run, err := d.RerunHandoff(ctx, repo, trigger, layer.RunnerTags)
		if err != nil {
			t.Fatalf("handoff at %s: %v", head, err)
		}
		t.Logf("commit=%s run=%s %s", head, run.ID, run.WebURL)
		if err = d.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": head}); err != nil {
			t.Fatal(err)
		}
	})
}

const produceHandoff = `set -euo pipefail
mkdir -p handoff/dist stale
printf 'payload:%s\000\377\n' "${NONCE:?}" > handoff/dist/payload.bin
printf 'inert bundle\n' > handoff/dist/payload.bin.sigstore.json
printf 'previous run\n' > stale/payload.bin
"$ENGINE" release dist-digest --dist-dir handoff/dist > handoff/current.digest
"$ENGINE" release dist-digest --dist-dir stale --manifest-root handoff/dist > handoff/stale.digest`

const verifyHandoff = `set -euo pipefail
printf 'payload:%s\000\377\n' "${NONCE:?}" > expected.bin
printf '%s  handoff/dist/payload.bin\n' "$(sha256sum expected.bin | cut -d' ' -f1)" | sha256sum --check --strict
expected=$(cat handoff/current.digest)
verify() { "$ENGINE" validate dist --dist-dir handoff/dist --expected-digest "$1"; }
reject() {
  if verify "$1" > refusal.log 2>&1; then
    echo "stale or modified handoff accepted" >&2
    exit 1
  fi
  grep -F 'digest mismatch across job boundary' refusal.log
}
verify "$expected"
reject "$(cat handoff/stale.digest)"
printf x >> handoff/dist/payload.bin
reject "$expected"
cp expected.bin handoff/dist/payload.bin
verify "$expected"
printf x >> handoff/dist/payload.bin.sigstore.json
reject "$expected"`

// An empty workspace can fail doctor validation. The runner must still be
// detected from the native job environment, without a provider override.
func runnerProbe(forge string) string {
	return `set -euo pipefail
status=0
"$ENGINE" doctor --format json > doctor.json 2> doctor.err || status=$?
test "$status" -le 1
grep -Eq '"runner":[[:space:]]*"` + forge + `"' doctor.json
grep -Eq '"forge_api":[[:space:]]*"` + forge + `"' doctor.json
if grep -Eq '^::(error|warning|group)( |::)' doctor.err; then exit 1; fi
`
}

const summaryReport = `"$ENGINE" report build xcode --xcode-version 16.0 --scheme Demo --version v1.0.0`

func outputProbe(forge string) string {
	const resolve = `"$ENGINE" release resolve-metadata --tag v9.9.9-parrun5 --repository livetest/outputs`
	if forge == "gitlab" {
		return `export CI_SUMMARY_FILE="$PWD/summary.md" CI_OUTPUT="$PWD/build.env"
` + summaryReport + ` > summary.log 2>&1
grep -q 'Xcode Build Summary' "$CI_SUMMARY_FILE"
grep -q 'Xcode Build Summary' summary.log
grep -q 'section_start:.*:forge_ci_summary_' summary.log
` + resolve + `
grep -qx 'VERSION=v9.9.9-parrun5' build.env
grep -qx 'VERSION_NO_V=9.9.9-parrun5' build.env
grep -qx 'PROJECT_NAME=outputs' build.env
`
	}

	return `env -u FORGEJO_STEP_SUMMARY -u GITHUB_STEP_SUMMARY -u CI_SUMMARY_FILE ` + summaryReport + ` > fallback.log 2>&1
grep -q 'Xcode Build Summary' fallback.log
` + resolve + `
target="${FORGEJO_OUTPUT:-${GITHUB_OUTPUT:?}}"
grep -qx 'version=v9.9.9-parrun5' "$target"
grep -qx 'version-no-v=9.9.9-parrun5' "$target"
grep -qx 'project-name=outputs' "$target"
`
}

func handoffImage(t *testing.T) string {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_HANDOFF_IMAGE") != "" {
		return pinnedImage(t, "HANDOFF_IMAGE")
	}

	return live.DefaultGoJobImage
}

func TestRunner_NativeStepSummary(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			if d.Name() != "forgejo" {
				t.Skip("requires native Forgejo summary files")
			}
			layer := publishedLayerFor(t, session, d)
			body := fmt.Sprintf(`on: [push]
jobs:
  summary:
    runs-on: %s
    container:
      image: %s
    steps:
      - uses: %s/%s/.forgejo/actions/setup-forge-ci@%s
      - shell: bash
        run: |
          set -euo pipefail
          ENGINE=forge-ci
          test -n "${FORGEJO_STEP_SUMMARY:?}"
          %s > summary.log 2>&1
          grep -q 'Xcode Build Summary' "$FORGEJO_STEP_SUMMARY"
          if grep -q 'Xcode Build Summary' summary.log; then exit 1; fi
`, labelsJSON(layer.RunnerTags), handoffImage(t), layer.WebBaseURL, layer.OwnerRepo, layer.SHA, summaryReport)
			live.RunScenario(workContext(t), t, d, live.Scenario{Label: "native-summary", FixtureDir: t.TempDir(), Trigger: live.Trigger{
				Kind: live.TriggerPush, Workflow: "summary.yml", BaseBranch: "main", Overlays: map[string]string{".forgejo/workflows/summary.yml": body},
			}})
		})
	}
}

func handoffWorkflow(layer live.PublishedLayer, forge, image string, interrupt bool) map[string]string {
	tags := labelsJSON(layer.RunnerTags)
	producer := runnerProbe(forge) + outputProbe(forge) + produceHandoff
	indent := func(script string) string { return strings.ReplaceAll(script, "\n", "\n          ") }
	if forge == "forgejo" {
		setup := layer.WebBaseURL + "/" + layer.OwnerRepo + "/.forgejo/actions/setup-forge-ci@" + layer.SHA
		gate := "  verify:\n    needs: produce"
		verify := verifyHandoff
		if interrupt {
			verify = `sha256sum handoff/current.digest handoff/stale.digest handoff/dist/payload.bin handoff/dist/payload.bin.sigstore.json
` + verify
			gate = fmt.Sprintf(`  hold:
    needs: produce
    runs-on: %s
    container:
      image: %s
    steps:
      - shell: bash
        env:
          RELEASED: ${{ vars.HANDOFF_RELEASED }}
        run: |
          set -eu
          if [ "$RELEASED" = yes ]; then exit 0; fi
          sleep 240
          exit 42
  verify:
    needs: hold`, tags, image)
		}

		return map[string]string{".forgejo/workflows/artifact.yml": fmt.Sprintf(`name: Artifact handoff
on: [push]
env:
  ENGINE: forge-ci
  NONCE: ${{ forgejo.run_id }}-${{ forgejo.sha }}
jobs:
  produce:
    runs-on: %[1]s
    container:
      image: %[2]s
    steps:
      - uses: %[3]s
      - id: metadata
        shell: bash
        run: |
          %[4]s
          forge-ci artifact upload --name release-control --dir handoff
      - shell: bash
        env:
          VERSION: ${{ steps.metadata.outputs.version }}
          VERSION_NO_V: ${{ steps.metadata.outputs.version-no-v }}
          PROJECT_NAME: ${{ steps.metadata.outputs.project-name }}
        run: |
          set -eu
          test "$VERSION" = v9.9.9-parrun5
          test "$VERSION_NO_V" = 9.9.9-parrun5
          test "$PROJECT_NAME" = outputs
%[6]s
    runs-on: %[1]s
    container:
      image: %[2]s
    steps:
      - uses: %[3]s
      - shell: bash
        run: |
          set -euo pipefail
          test ! -e handoff
          forge-ci artifact download --name release-control --dir handoff
          %[5]s
`, tags, image, setup, indent(producer), indent(verify), gate)}
	}

	return map[string]string{".gitlab-ci.yml": fmt.Sprintf(`stages: [produce, verify]
default:
  image: %s
  tags: %s
  before_script:
    - |
      set -euo pipefail
      export ENGINE="$CI_PROJECT_DIR/forge-ci"
      export NONCE="${CI_PIPELINE_ID:?}-${CI_COMMIT_SHA:?}"
      curl -fsS --cacert "${CI_SERVER_TLS_CA_FILE:?}" -o "$ENGINE" '%s/api/v4/projects/%d/packages/generic/forge-ci/%s/forge-ci-linux-amd64'
      printf '%%s  %%s\n' '%s' "$ENGINE" | sha256sum --check --strict
      chmod 0500 "$ENGINE"
variables:
  GIT_STRATEGY: empty
produce:
  stage: produce
  script:
    - |
          %s
  artifacts:
    paths: [handoff/]
    reports:
      dotenv: build.env
    expire_in: 1 hour
verify:
  stage: verify
  needs:
    - job: produce
      artifacts: true
  script:
    - |
          set -eu
          test "$VERSION" = v9.9.9-parrun5
          test "$VERSION_NO_V" = 9.9.9-parrun5
          test "$PROJECT_NAME" = outputs
          %s
`, image, tags, layer.WebBaseURL, layer.Repo.ID, layer.EngineDigest, layer.EngineDigest, indent(producer), indent(verifyHandoff))}
}

func TestOfflineRunnerDetection(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to exercise runner detection")
	}
	for forge, markers := range map[string][]string{"forgejo": {"FORGEJO_ACTIONS=true", "GITHUB_ACTIONS=true"}, "gitlab": {"GITLAB_CI=true"}} {
		t.Run(forge, func(t *testing.T) {
			cmd := exec.CommandContext(workContext(t), "bash", "-c", runnerProbe(forge)+outputProbe(forge))
			cmd.Dir = t.TempDir()
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "ENGINE=" + binary, "FORGEJO_OUTPUT=outputs"}, markers...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("runner probe: %v: %s", err, out)
			}
		})
	}
}

// Run the actual job commands against the caller's CLI in two local workspaces.
// The provider transport itself is exercised only by TestArtifact_NativeHandoff.
func TestOfflineArtifactHandoff(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to exercise the built CLI")
	}
	source := t.TempDir()
	run := func(dir, script, nonce string) error {
		cmd := exec.CommandContext(workContext(t), "bash", "-c", script)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "ENGINE="+binary, "NONCE="+nonce)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}

		return nil
	}
	if err := run(source, produceHandoff, "run-1"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, nonce string
		copy, ok    bool
	}{
		{"fresh", "run-1", true, true}, {"stale", "run-2", true, false}, {"missing", "run-1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.copy {
				if err := os.CopyFS(filepath.Join(dir, "handoff"), os.DirFS(filepath.Join(source, "handoff"))); err != nil {
					t.Fatal(err)
				}
			}
			if err := run(dir, verifyHandoff, tc.nonce); (err == nil) != tc.ok {
				t.Fatalf("unexpected handoff result: %v", err)
			}
		})
	}
}
