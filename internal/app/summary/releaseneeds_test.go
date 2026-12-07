// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package summary_test

import (
	"errors"
	"testing"

	appsummary "github.com/diggsweden/forge-ci/internal/app/summary"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestReleaseSummaryInput_ApplyJobResults_ReadsTheOrchestratorNeeds(t *testing.T) {
	t.Parallel()

	in := appsummary.ReleaseSummaryInput{ReleaseVersion: "v1.2.3"}

	err := in.ApplyJobResults(`{
		"resolve-bootstrap": {"result": "success", "outputs": {"engine": "x"}},
		"canonical-cli": {"result": "success", "outputs": {}},
		"parse-config": {"result": "success", "outputs": {"build-stage-plan-json": "{\"b\":1}", "publish-stage-plan-json": "{\"p\":1}"}},
		"validate-prerequisites": {"result": "success", "outputs": {}},
		"execute-prepare-stage": {"result": "success", "outputs": {"result-json": "{\"prepare\":1}", "release-sha": "abc"}},
		"validate-release-tag": {"result": "success", "outputs": {}},
		"execute-build-stage": {"result": "failure", "outputs": {"result-json": "{\"build\":1}"}},
		"execute-publish-stage": {"result": "skipped", "outputs": {}},
		"sign-images": {"result": "skipped", "outputs": {}},
		"promote-images": {"result": "cancelled", "outputs": {"first-result": "success", "dev-result": "failure", "staging-result": "", "production-result": "", "ladder": "true"}},
		"create-release": {"result": "skipped", "outputs": {}}
	}`)
	if err != nil {
		t.Fatal(err)
	}

	want := appsummary.ReleaseSummaryInput{
		ReleaseVersion: "v1.2.3",
		SetupResult:    "success", PlanResult: "success", RequestResult: "success", ReleaseTagResult: "success",
		BuildPlanJSON: `{"b":1}`, PublishPlanJSON: `{"p":1}`,
		PrepareStageResult: "success", PrepareStageJSON: `{"prepare":1}`,
		BuildStageResult: "failure", BuildStageJSON: `{"build":1}`,
		PublishStageResult: "skipped", SignImagesResult: "skipped",
		PromoteResult: "cancelled", PromoteFinalResult: "success", PromoteDevResult: "failure", PromoteLadder: true,
		CreateReleaseResult: "skipped",
	}

	if in.SetupResult != want.SetupResult || in.PlanResult != want.PlanResult || in.RequestResult != want.RequestResult ||
		in.ReleaseTagResult != want.ReleaseTagResult || in.BuildPlanJSON != want.BuildPlanJSON || in.PublishPlanJSON != want.PublishPlanJSON ||
		in.PrepareStageResult != want.PrepareStageResult || in.PrepareStageJSON != want.PrepareStageJSON ||
		in.BuildStageResult != want.BuildStageResult || in.BuildStageJSON != want.BuildStageJSON ||
		in.PublishStageResult != want.PublishStageResult || in.PublishStageJSON != "" || in.SignImagesResult != want.SignImagesResult ||
		in.PromoteResult != want.PromoteResult || in.PromoteFinalResult != want.PromoteFinalResult ||
		in.PromoteDevResult != want.PromoteDevResult || in.PromoteStagingResult != "" || in.PromoteReleaseResult != "" ||
		in.PromoteLadder != want.PromoteLadder || in.CreateReleaseResult != want.CreateReleaseResult || in.ReleaseVersion != want.ReleaseVersion {
		t.Errorf("applied input = %+v, want %+v", in, want)
	}
}

func TestReleaseSummaryInput_ApplyJobResults_EmptyChangesNothing(t *testing.T) {
	t.Parallel()

	in := appsummary.ReleaseSummaryInput{SetupResult: "success"}
	if err := in.ApplyJobResults("  "); err != nil || in.SetupResult != "success" {
		t.Fatalf("ApplyJobResults(blank) = %v, input %+v; want no change", err, in)
	}
}

func TestReleaseSummaryInput_ApplyJobResults_RefusesMalformedMaps(t *testing.T) {
	t.Parallel()

	for name, raw := range map[string]string{
		"not an object":    `[]`,
		"job named twice":  `{"sign-images":{"result":"success"},"sign-images":{"result":"failure"}}`,
		"duplicate result": `{"sign-images":{"result":"success","result":"failure"}}`,
		"non-string out":   `{"promote-images":{"result":"success","outputs":{"ladder":true}}}`,
		"ladder not bool":  `{"promote-images":{"result":"success","outputs":{"ladder":"maybe"}}}`,
		"trailing data":    `{} {}`,
	} {
		in := appsummary.ReleaseSummaryInput{}
		if err := in.ApplyJobResults(raw); !errors.Is(err, errs.ErrMalformedInput) {
			t.Errorf("%s: err = %v, want ErrMalformedInput", name, err)
		}
	}
}
