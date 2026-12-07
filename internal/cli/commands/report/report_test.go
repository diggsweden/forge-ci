// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package report_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	reportcmd "github.com/diggsweden/forge-ci/internal/cli/commands/report"
	"github.com/diggsweden/forge-ci/internal/testutil/ghaenv"
	"github.com/diggsweden/forge-ci/internal/testutil/testfs"
)

func TestPRCmd_PrefersPathOverInlineJSON(t *testing.T) {
	env := ghaenv.Setup(t)
	fsys := testfs.NewReal(t)
	path := fsys.WriteFile("quality.json", []byte(`{"version":1,"stage":"pr-quality","result":"failure","ran":true,"targets":{"nanolinter":"failure","swift":"skipped"}}`))

	env.Setenv("PROJECT_TYPE", "maven")
	env.Setenv("CI_BRANCH", "feat/my-branch")
	env.Setenv("CI_COMMIT", "abc1234567890")
	env.Setenv("CI_ACTOR", "test-user")
	env.Setenv("CI_RUN_URL", "https://example.com/run/1")
	env.Setenv("QUALITY_STAGE_RESULT_PATH", path)
	env.Setenv("QUALITY_STAGE_RESULT_JSON", `{"version":1,"stage":"pr-quality","result":"success","ran":true,"targets":{"nanolinter":"success","swift":"success"}}`)

	cmd := reportcmd.New()
	if err := cmd.Run(context.Background(), []string{"report", "pr"}); err != nil {
		t.Fatal(err)
	}

	body := env.Summary()
	for _, want := range []string{"| Nanolinter | ✗ |"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

// An --extra value may hold commas; split on them, the second half became a
// pair without '=' and the command refused it.
func TestStageResultCmd_KeepsCommasInAPairValue(t *testing.T) {
	env := ghaenv.Setup(t)
	fsys := testfs.NewReal(t)
	env.Setenv("CI_RESULTS_DIR", fsys.MkdirAll("ci-results"))
	env.Setenv("STAGE_PLAN_JSON", `{"version":1,"stage":"build","targets":{"maven":{"runs":true}}}`)

	cmd := reportcmd.New()
	if err := cmd.Run(context.Background(), []string{"report", "stage-result", "--result", "maven=success", "--extra", "platforms=linux/amd64,linux/arm64"}); err != nil {
		t.Fatal(err)
	}

	if body := string(fsys.ReadFile("ci-results/build-result.json")); !strings.Contains(body, "linux/amd64,linux/arm64") {
		t.Errorf("manifest lost the comma-separated value: %s", body)
	}
}

func TestStageResultCmd_WritesOutputsAndManifest(t *testing.T) {
	env := ghaenv.Setup(t)
	fsys := testfs.NewReal(t)
	resultsDir := fsys.MkdirAll("ci-results")
	env.Setenv("CI_RESULTS_DIR", resultsDir)
	env.Setenv("STAGE_PLAN_JSON", `{"version":1,"stage":"build","targets":{"maven":{"runs":true},"npm":{"runs":false}}}`)

	cmd := reportcmd.New()
	if err := cmd.Run(context.Background(), []string{"report", "stage-result", "--result", "maven=success", "--extra", "project_type=maven"}); err != nil {
		t.Fatal(err)
	}

	if got := env.Output("stage-ran"); got != "true" {
		t.Errorf("stage-ran = %q", got)
	}

	if got := env.Output("stage-result"); got != "success" {
		t.Errorf("stage-result = %q", got)
	}

	if got := env.Output("result-json"); !strings.Contains(got, `"stage":"build"`) {
		t.Errorf("result-json = %q", got)
	}

	data := fsys.ReadFile("ci-results/build-result.json")

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}

	if doc["stage"] != "build" || doc["result"] != "success" {
		t.Errorf("manifest = %v", doc)
	}

	if _, err := os.Stat(fsys.Path("ci-results", "build-result.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
}

// The job-results map is the normal source of `report release`; a per-job
// flag on the command line still overrides it, and a stray variable or plan
// entry of the same name cannot rewrite the row.
func TestReleaseCmd_PerJobFlagOverridesTheJobResults(t *testing.T) {
	const needs = `{"canonical-cli":{"result":"success"},"parse-config":{"result":"success","outputs":{}},` +
		`"validate-prerequisites":{"result":"success"},"create-release":{"result":"success"}}`

	for name, tc := range map[string]struct {
		args []string
		plan string
		env  string
		want string
	}{
		"map alone":      {want: "| `Publish: release` | ✓"},
		"flag override":  {args: []string{"--create-release-result", "failure"}, want: "| `Publish: release` | ✗"},
		"plan ignored":   {plan: `{"report release":{"create-release-result":"failure"}}`, want: "| `Publish: release` | ✓"},
		"stray variable": {env: "failure", want: "| `Publish: release` | ✓"},
	} {
		t.Run(name, func(t *testing.T) {
			env := ghaenv.Setup(t)
			fsys := testfs.NewReal(t)

			env.Setenv("JOB_RESULTS", needs)
			env.Setenv("CREATE_RELEASE_RESULT", tc.env)

			if tc.plan != "" {
				env.Setenv("FORGE_CI_PLAN", fsys.WriteFile("plan.json", []byte(tc.plan)))
			}

			cmd := reportcmd.New()
			if err := cmd.Run(context.Background(), append([]string{"report", "release", "--release-version", "v1.2.3"}, tc.args...)); err != nil {
				t.Fatal(err)
			}

			if body := env.Summary(); !strings.Contains(body, tc.want) {
				t.Errorf("summary lacks %q:\n%s", tc.want, body)
			}
		})
	}
}
