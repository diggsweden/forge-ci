// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package summary

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domainsummary "github.com/diggsweden/forge-ci/internal/domain/summary"
)

// The GitHub release orchestrator's jobs the release summary reads, by job
// id, and the outputs it reads of them. The summary job passes a
// {job:{result,outputs}} map of just these fields (not whole needs, which
// carries every output), so these ids are the whole contract between the
// orchestrator and the summary; the workflow guard pins them to the
// orchestrator's job graph.
const (
	ReleaseJobSetup         = "canonical-cli"
	ReleaseJobPlan          = "parse-config"
	ReleaseJobRequest       = "validate-prerequisites"
	ReleaseJobPrepare       = "execute-prepare-stage"
	ReleaseJobReleaseTag    = "validate-release-tag"
	ReleaseJobBuild         = "execute-build-stage"
	ReleaseJobPublish       = "execute-publish-stage"
	ReleaseJobSignImages    = "sign-images"
	ReleaseJobPromote       = "promote-images"
	ReleaseJobCreateRelease = "create-release"
)

// ReleaseJobOutputs names, per job id, the outputs the release summary reads:
// the ones ApplyJobResults reads, recorded by running its reader.
func ReleaseJobOutputs() map[string][]string {
	read := map[string][]string{}

	var in ReleaseSummaryInput

	_ = in.applyNeeds(
		func(string) string { return "" },
		func(job, name string) string {
			read[job] = append(read[job], name)

			return ""
		})

	return read
}

// ReleaseJobIDs lists every job id the release summary reads.
func ReleaseJobIDs() []string {
	return []string{
		ReleaseJobSetup, ReleaseJobPlan, ReleaseJobRequest, ReleaseJobPrepare, ReleaseJobReleaseTag,
		ReleaseJobBuild, ReleaseJobPublish, ReleaseJobSignImages, ReleaseJobPromote, ReleaseJobCreateRelease,
	}
}

// ApplyJobResults fills the job results, stage plans and stage results from
// the orchestrator's job-results map, the needs fields named above. A job
// the map does not name stays empty, as a job that did not report. An empty
// map changes nothing: GitLab and Forgejo name their jobs with Jobs instead.
func (in *ReleaseSummaryInput) ApplyJobResults(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	needs, err := domainsummary.ParseJobNeeds([]byte(raw))
	if err != nil {
		return fmt.Errorf("job-results: %w", err)
	}

	return in.applyNeeds(
		func(job string) string { return needs[job].Result },
		func(job, name string) string { return needs[job].Outputs[name] })
}

// applyNeeds fills the summary from a job's result and its named outputs.
// It is the one list of what the summary reads: ReleaseJobOutputs records
// the outputs by running it.
func (in *ReleaseSummaryInput) applyNeeds(result func(job string) string, output func(job, name string) string) error {
	in.SetupResult = result(ReleaseJobSetup)
	in.PlanResult = result(ReleaseJobPlan)
	in.RequestResult = result(ReleaseJobRequest)
	in.ReleaseTagResult = result(ReleaseJobReleaseTag)
	in.BuildPlanJSON = output(ReleaseJobPlan, "build-stage-plan-json")
	in.PublishPlanJSON = output(ReleaseJobPlan, "publish-stage-plan-json")
	in.PrepareStageResult = result(ReleaseJobPrepare)
	in.PrepareStageJSON = output(ReleaseJobPrepare, "result-json")
	in.BuildStageResult = result(ReleaseJobBuild)
	in.BuildStageJSON = output(ReleaseJobBuild, "result-json")
	in.PublishStageResult = result(ReleaseJobPublish)
	in.PublishStageJSON = output(ReleaseJobPublish, "result-json")
	in.SignImagesResult = result(ReleaseJobSignImages)
	in.PromoteResult = result(ReleaseJobPromote)
	in.PromoteFinalResult = output(ReleaseJobPromote, "first-result")
	in.PromoteDevResult = output(ReleaseJobPromote, "dev-result")
	in.PromoteStagingResult = output(ReleaseJobPromote, "staging-result")
	in.PromoteReleaseResult = output(ReleaseJobPromote, "production-result")
	in.CreateReleaseResult = result(ReleaseJobCreateRelease)

	in.PromoteLadder = false

	if ladder := output(ReleaseJobPromote, "ladder"); ladder != "" {
		var err error
		if in.PromoteLadder, err = strconv.ParseBool(ladder); err != nil {
			return fmt.Errorf("job-results: %s output ladder %q is not a boolean: %w", ReleaseJobPromote, ladder, errs.ErrMalformedInput)
		}
	}

	return nil
}
