// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package summary_test

import (
	"errors"
	"testing"

	appsummary "github.com/diggsweden/forge-ci/internal/app/summary"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
)

func TestReleaseSummaryInput_ApplyJobResults_ReadsTheOrchestratorNeeds(t *testing.T) {
	t.Parallel()

	in := appsummary.ReleaseSummaryInput{ReleaseVersion: "v1.2.3"}

	err := in.ApplyJobResults(`{
		"resolve-bootstrap": {"result": "success", "outputs": {"engine": "x"}},
		"parse-config": {"result": "success", "outputs": {"build-stage-plan-json": "{\"b\":1}", "publish-stage-plan-json": "{\"p\":1}"}},
		"validate-prerequisites": {"result": "success", "outputs": {}},
		"generate-full-changelog": {"result": "success", "outputs": {}},
		"prepare-version-files": {"result": "skipped", "outputs": {}},
		"version-bump": {"result": "success", "outputs": {}},
		"validate-release-tag": {"result": "success", "outputs": {}},
		"admit-signer-runner": {"result": "skipped", "outputs": {}},
		"build-maven": {"result": "failure", "outputs": {}},
		"build-npm": {"result": "skipped", "outputs": {}},
		"build-gradle": {"result": "skipped", "outputs": {}},
		"build-go": {"result": "skipped", "outputs": {}},
		"build-cargo": {"result": "skipped", "outputs": {}},
		"build-gradle-android": {"result": "skipped", "outputs": {}},
		"build-xcode-ios": {"result": "skipped", "outputs": {}},
		"publish-forge-packages": {"result": "skipped", "outputs": {}},
		"publish-maven-central": {"result": "skipped", "outputs": {}},
		"publish-xcode-ios": {"result": "skipped", "outputs": {}},
		"publish-google-play": {"result": "skipped", "outputs": {}},
		"publish-containers": {"result": "skipped", "outputs": {}},
		"cargo-container-first": {"result": "skipped", "outputs": {}},
		"go-container-first": {"result": "skipped", "outputs": {}},
		"sign-images": {"result": "skipped", "outputs": {}},
		"promote-images": {"result": "cancelled", "outputs": {"first-result": "success", "dev-result": "failure", "staging-result": "", "production-result": "", "ladder": "true"}},
		"create-release": {"result": "skipped", "outputs": {}}
	}`)
	if err != nil {
		t.Fatal(err)
	}

	if in.PlanResult != "success" || in.RequestResult != "success" || in.PrepareChangelogResult != "success" ||
		in.PrepareVersionFilesResult != "skipped" || in.VersionBumpResult != "success" ||
		in.ReleaseTagResult != "success" || in.AdmitSignerRunnerResult != "skipped" ||
		in.BuildPlanJSON != `{"b":1}` || in.PublishPlanJSON != `{"p":1}` ||
		in.BuildResults[pipeline.TargetMaven] != "failure" || in.PublishResults[pipeline.TargetContainers] != "skipped" ||
		in.SignImagesResult != "skipped" || in.PromoteResult != "cancelled" ||
		in.PromoteFinalResult != "success" || in.PromoteDevResult != "failure" || !in.PromoteLadder ||
		in.CreateReleaseResult != "skipped" || in.ReleaseVersion != "v1.2.3" {
		t.Errorf("applied input = %+v", in)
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
