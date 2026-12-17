// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/app/baseimages"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

const (
	baseStageParent = `{"ref":"registry.example/owner/base@sha256:` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `","input_id":"` + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" + `"}`
	baseStageRef    = "registry.example/owner/base@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func TestBaseImagesExample_PromotionAndCleanupInputs(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}

	const example = "examples/base-images/"

	parent := &baseimages.BaseImageParent{Ref: baseStageRef, InputID: strings.Repeat("b", 64)}
	for _, tc := range []struct {
		job, step string
		flavors   []string
		parent    *baseimages.BaseImageParent
	}{
		{"base-plan", "Plan the base", []string{"base"}, nil},
		{"flavors-plan", "Plan the flavors", []string{"tools", "debug"}, parent},
	} {
		t.Run(tc.job, func(t *testing.T) {
			t.Parallel()
			box := newSandbox(t, tc.job)
			box.write("base-plan.sh", string(reporoot.ReadFile(t, example+"base-plan.sh")), 0o600)

			for _, flavor := range tc.flavors {
				box.write("images/"+flavor+"/Containerfile", "FROM scratch\n", 0o600)
			}

			run := jobStep(t, example+"forgejo/release-workflow.yml", tc.job, tc.step).Run

			got := box.run(run, "BASE_IMAGE_REPOSITORY=registry.example/owner/base", "PARENT_REF="+parent.Ref, "PARENT_INPUT_ID="+parent.InputID)
			if got.status != 0 {
				t.Fatalf("plan failed: %s", got.stderr)
			}

			raw, expected, ok := strings.Cut(strings.TrimSpace(box.output()), "\nexpected-inputs-json=")

			var (
				plan   pipeline.ReleaseImagesPlan
				inputs []baseimages.BaseInput
			)
			if !ok || json.Unmarshal([]byte(strings.TrimPrefix(raw, "plan=")), &plan) != nil ||
				json.Unmarshal([]byte(expected), &inputs) != nil || len(inputs) != len(tc.flavors) || len(plan.Images) != len(inputs) {
				t.Fatalf("unexpected stage outputs: %s", box.output())
			}

			for i, in := range inputs {
				image := plan.Images[i]

				want := baseimages.BaseInput{Flavor: tc.flavors[i], BaseInputID: image.BaseInputID, ContentID: image.BaseInputID, ParentBase: tc.parent}
				if !reflect.DeepEqual(in, want) || len(in.BaseInputID) != 64 ||
					image.FinalTagName != in.BaseInputID+"-"+in.Flavor || image.CandidateTag != "staging-"+in.ContentID+"-"+in.Flavor {
					t.Fatalf("expectation %+v does not match the stage plan: %s", in, raw)
				}
			}
		})
	}
}

// The plan step names the stage by the parent input alone: a root runs the
// base-images plan verb with no parent flag, a child the same verb with the
// caller's parent. The step decides no architecture itself: every runner
// input reaches the engine's admission as the caller passed it, empty or not.
func TestBaseImagesWorkflow_PlansTheStageItsParentNames(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"base-image-lifecycle.yml"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			checkBaseStagePlanning(t, file)
		})
	}
}

func checkBaseStagePlanning(t *testing.T, file string) {
	t.Helper()

	run := workflowStep(t, file, "plan", "Admit the base plan").Run

	for _, tc := range []struct {
		name, parent, amd64, arm64 string
	}{
		{name: "root", amd64: `["builder"]`},
		{name: "child", parent: baseStageParent, amd64: `["builder", "x64"]`, arm64: `["builder-arm"]`},
		{name: "no build runner", arm64: "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "base-plan")
			got := box.run(run, "STAGE_REQUIRED=true", "HELPERS_DIR="+box.root, "GITHUB_WORKSPACE="+box.root, "RUNNER_TEMP="+box.root,
				"STAGE_FLAVORS=base", "IMAGE_PLAN_JSON={\"builds\":[]}", "PARENT_BASE_JSON="+tc.parent, "IMAGE_REPOSITORY=registry.example/owner/base",
				"RELEASE_SHA=cccc", "FORGEJO_SERVER=https://forge.example", "FORGEJO_REPO=owner/app",
				`RUNS_ON=["ordinary"]`, "BUILD_RUNS_ON_LINUX_AMD64="+tc.amd64, "BUILD_RUNS_ON_LINUX_ARM64="+tc.arm64)
			argv := box.argv()

			if got.status != 0 || len(argv) < 3 || argv[1] != "base-images" || argv[2] != "plan" {
				t.Fatalf("status=%d argv=%v stderr=%s", got.status, argv, got.stderr)
			}

			var inputs []string

			for at, arg := range argv {
				if arg == "--runner-input" && at+1 < len(argv) {
					inputs = append(inputs, argv[at+1])
				}
			}

			want := []string{`runs-on=["ordinary"]`, "build-runs-on-linux-amd64=" + tc.amd64, "build-runs-on-linux-arm64=" + tc.arm64}
			if !slices.Equal(inputs, want) || slices.Contains(argv, "--runner-archs") {
				t.Fatalf("runner inputs: argv=%v, want %v", argv, want)
			}

			at := slices.Index(argv, "--parent-base-json")
			if (at >= 0) != (tc.parent != "") || (at >= 0 && argv[at+1] != tc.parent) {
				t.Fatalf("parent: argv=%v, want %q", argv, tc.parent)
			}

			if file == "base-image-lifecycle.yml" {
				at := slices.Index(argv, "--stage-flavors")
				if at < 0 || at+1 >= len(argv) || argv[at+1] != "base" {
					t.Fatalf("lifecycle must admit only its selected flavor: %v", argv)
				}
			}
		})
	}
}

// Base images take the administrator's vulnerability setting exactly as
// release images do, and the publication of a root and of a child passes it
// to the engine: without it the gate could only report.
func TestBaseImagesWorkflow_PassesTheVulnerabilitySettingToPublication(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"base-image-lifecycle.yml"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			checkBaseStageScanGate(t, file)
		})
	}
}

func checkBaseStageScanGate(t *testing.T, file string) {
	t.Helper()

	type inputs struct {
		On struct {
			WorkflowCall struct {
				Inputs map[string]map[string]any `yaml:"inputs"`
			} `yaml:"workflow_call"`
		} `yaml:"on"`
	}

	var base, release inputs

	loadYAML(t, ".forgejo/workflows/"+file, &base)
	loadYAML(t, ".forgejo/workflows/release-images.yml", &release)

	const setting = "enforce-vulnerabilities"
	if want, got := release.On.WorkflowCall.Inputs[setting], base.On.WorkflowCall.Inputs[setting]; want == nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s declares %s as %v, release-images.yml as %v", file, setting, got, want)
	}

	publish := workflowStep(t, file, "publish", "Scan and publish the unsigned candidate")
	if publish.Env["BASE_IMAGES_ADMIN_VULNERABILITIES"] != "${{ inputs['enforce-vulnerabilities'] }}" {
		t.Fatalf("the publication step does not read the input: %v", publish.Env)
	}

	for stage, parent := range map[string]string{"root": "", "child": baseStageParent} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "base-publish")
			box.write(".engine/bin/forge-ci", `#!/usr/bin/env bash
set -euo pipefail
case "$2" in
login) cat >/dev/null ;;
base-images)
  printf '%s\0' "$@" >"${FAKE_ARGV_LOG:?}"
  exit 65
  ;;
*) exit 99 ;;
esac
`, 0o700)

			if err := os.Mkdir(filepath.Join(box.root, "source"), 0o700); err != nil {
				t.Fatal(err)
			}

			env := []string{
				"STAGE_REQUIRED=true",
				"STAGE_FLAVORS=base",
				"HELPERS_DIR=" + box.root, "GITHUB_WORKSPACE=" + box.root, "RUNNER_TEMP=" + box.root,
				"IMAGE_PLAN_JSON={}", "PARENT_BASE_JSON=" + parent, "IMAGE_REPOSITORY=registry.example/owner/base", "RELEASE_SHA=cccc",
				"REGISTRY_TOKEN=fixture-token", "REGISTRY_USER=", "FORGEJO_SERVER=https://forge.example", "FORGEJO_REPO=owner/app",
			}

			if got := box.run(publish.Run, env...); got.status == 0 || box.argv() != nil {
				t.Fatalf("publication ran without the setting: status=%d argv=%v", got.status, box.argv())
			}

			got := box.run(publish.Run, slices.Concat(env, []string{"BASE_IMAGES_ADMIN_VULNERABILITIES=true"})...)
			argv := box.argv()

			if got.status != 65 || len(argv) < 3 || argv[2] != "publish" || !strings.Contains(strings.Join(argv, " "), "--enforce vulnerabilities=true") ||
				slices.Contains(argv, "--parent-base-json") != (parent != "") {
				t.Fatalf("status=%d argv=%v stderr=%s", got.status, argv, got.stderr)
			}
		})
	}
}

// With expected-ref the verification step authenticates exactly one base and
// hands on only what the engine printed. It never falls back to discovery,
// and it refuses to run without the registry token.
func TestBaseVerificationWorkflow_AuthenticatesOneExactParent(t *testing.T) {
	t.Parallel()

	run := workflowStep(t, "verify-base-container-images.yml", "verify-base-container-images", "Verify existing base images").Run

	for _, mode := range []string{"authenticated", "refused", "no-token"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "base-parent")
			box.write(".engine/bin/forge-ci", `#!/usr/bin/env bash
set -euo pipefail
test -z "${REGISTRY_TOKEN:-}"
case "$2" in
login)
  cat >/dev/null
  while (($#)); do if [ "$1" = --auth-file ]; then printf fixture-auth >"$2"; fi; shift; done
  ;;
base-images)
  printf '%s\0' "$@" >"${FAKE_ARGV_LOG:?}"
  test "$MODE" != refused || exit 65
  printf '{"root":%s}\n' "$PARENT"
  ;;
*) exit 99 ;;
esac
`, 0o700)

			for _, dir := range []string{"private", "consumer"} {
				if err := os.Mkdir(filepath.Join(box.root, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}

			token := "fixture-token"
			if mode == "no-token" {
				token = ""
			}

			inputs := `[{"flavor":"root","base_input_id":"` + strings.Repeat("b", 64) + `"}]`
			got := box.run(run, "HELPERS_DIR="+box.root, "SIGNER_WORKSPACE="+filepath.Join(box.root, "private"),
				"CONSUMER_WORKSPACE="+filepath.Join(box.root, "consumer"), "MODE="+mode, "PARENT="+baseStageParent,
				"TRUSTED_KEY_INPUT=fixture-key", "TRUSTED_KEY_SHA256_INPUT=fixture-digest",
				"EXPECTED_REPOSITORY=registry.example/owner/base", "FORGEJO_SERVER=https://forge.example", "FORGEJO_REPO=owner/app",
				"REGISTRY_TOKEN="+token, "REGISTRY_USER=", "EXPECTED_REF="+baseStageRef, "BASE_INPUTS_JSON="+inputs)
			argv, output := box.argv(), box.output()

			if mode != "authenticated" {
				if got.status == 0 || strings.Contains(output, "parent_base_json") {
					t.Fatalf("mode=%s status=%d outputs=%q", mode, got.status, output)
				}

				if mode == "no-token" && argv != nil {
					t.Fatalf("authentication ran without a registry token: %v", argv)
				}

				return
			}

			if got.status != 0 || output != "parent_base_json="+baseStageParent+"\n" {
				t.Fatalf("status=%d outputs=%q stderr=%s", got.status, output, got.stderr)
			}

			if len(argv) < 3 || argv[2] != "validate-promoted" || !slices.Contains(argv, "--auth-file") {
				t.Fatalf("argv=%v", argv)
			}

			promoted := `[{"flavor":"root","ref":"` + baseStageRef + `"}]`
			for flag, want := range map[string]string{"--promoted-json": promoted, "--base-inputs-json": inputs} {
				if at := slices.Index(argv, flag); at < 0 || argv[at+1] != want {
					t.Fatalf("%s: argv=%v", flag, argv)
				}
			}
		})
	}
}

// Both image workflows hand the ledger on as one single-line output: a
// caller admits it with `forge-ci platform dependency`, which refuses a
// multi-line value, and the engine writes the ledger indented.
func TestImageWorkflows_EmitTheLedgerOnOneLine(t *testing.T) {
	t.Parallel()

	const ledger = "[\n  {\n    \"flavor\": \"core\",\n    \"ref\": \"" + baseStageRef + "\"\n  }\n]\n"

	for _, tc := range []struct {
		workflow, job, step, engine string
		env                         []string
	}{
		{
			workflow: "base-image-lifecycle.yml", job: "publish", step: "Scan and publish the unsigned candidate",
			engine: `case "$2 ${3:-}" in
'login '*) cat >/dev/null ;;
'base-images declared-inputs') printf '[]\n' ;;
'base-images publish')
  while (($#)); do if [ "$1" = --output-dir ]; then mkdir -p "$2/dist" && printf '%s' "${LEDGER}" >"$2/dist/base-images.json"; fi; shift; done
  ;;
*) exit 99 ;;
esac`,
			env: []string{
				"STAGE_REQUIRED=true", "STAGE_FLAVORS=core", "IMAGE_PLAN_JSON={}", "PARENT_BASE_JSON=", "IMAGE_REPOSITORY=registry.example/owner/base", "RELEASE_SHA=cccc",
				"REGISTRY_TOKEN=fixture-token", "REGISTRY_USER=", "BASE_IMAGES_ADMIN_VULNERABILITIES=true",
			},
		},
		{
			workflow: "release-images.yml", job: "publish", step: "Scan and publish the image candidates",
			engine: `case "$1 $2" in
'container login') cat >/dev/null ;;
'container release-images')
  while (($#)); do if [ "$1" = --output-dir ]; then mkdir -p "$2" && printf '%s' "${LEDGER}" >"$2/release-images.json"; fi; shift; done
  ;;
*) exit 99 ;;
esac`,
			env: []string{
				"IMAGE_ARTIFACT_NAMESPACE=forge-ci-layer", "IMAGE_REPOSITORY=registry.example/owner/app", "RELEASE_SHA=cccc", "RELEASE_TAG=v1.2.3",
				"REGISTRY_TOKEN=fixture-token", "REGISTRY_USER=owner", "RELEASE_IMAGES_ADMIN_VULNERABILITIES=true",
			},
		},
	} {
		t.Run(tc.workflow, func(t *testing.T) {
			t.Parallel()

			box := newSandbox(t, "image-ledger")
			box.write(".engine/bin/forge-ci", "#!/usr/bin/env bash\nset -euo pipefail\n"+tc.engine+"\n", 0o700)

			if err := os.Mkdir(filepath.Join(box.root, "source"), 0o700); err != nil {
				t.Fatal(err)
			}

			got := box.run(workflowStep(t, tc.workflow, tc.job, tc.step).Run, slices.Concat([]string{
				"HELPERS_DIR=" + box.root, "GITHUB_WORKSPACE=" + box.root, "RUNNER_TEMP=" + box.root, "LEDGER=" + ledger,
				"FORGEJO_SERVER=https://forge.example", "FORGEJO_REPO=owner/app",
			}, tc.env)...)
			if got.status != 0 {
				t.Fatalf("status=%d stderr=%s", got.status, got.stderr)
			}

			var values []string

			for line := range strings.Lines(box.output()) {
				if value, ok := strings.CutPrefix(line, "ledger-json="); ok {
					values = append(values, strings.TrimSuffix(value, "\n"))
				}
			}

			var want, value bytes.Buffer
			if err := json.Compact(&want, []byte(ledger)); err != nil {
				t.Fatal(err)
			}

			if len(values) != 1 || json.Compact(&value, []byte(values[0])) != nil || value.String() != want.String() {
				t.Fatalf("ledger-json is not the ledger on one line: outputs=%q", box.output())
			}
		})
	}
}
