// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package summary

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	domainsummary "github.com/diggsweden/forge-ci/internal/domain/summary"
)

// The GitHub release orchestrator's jobs the release summary reads, by job
// id, and the outputs it reads of them. The summary job passes a
// {job:{result,outputs}} map of just these fields (not whole needs, which
// carries every output), so these ids are the whole contract between the
// orchestrator and the summary; the workflow guard pins them to the
// orchestrator's job graph.
const (
	ReleaseJobPlan                 = "parse-config"
	ReleaseJobRequest              = "validate-prerequisites"
	ReleaseJobPrepareChangelog     = "generate-full-changelog"
	ReleaseJobPrepareVersionFiles  = "prepare-version-files"
	ReleaseJobVersionBump          = "version-bump"
	ReleaseJobReleaseTag           = "validate-release-tag"
	ReleaseJobAdmitSignerRunner    = "admit-signer-runner"
	ReleaseJobBuildMaven           = "build-maven"
	ReleaseJobBuildNPM             = "build-npm"
	ReleaseJobBuildGradle          = "build-gradle"
	ReleaseJobBuildGo              = "build-go"
	ReleaseJobBuildCargo           = "build-cargo"
	ReleaseJobBuildGradleAndroid   = "build-gradle-android"
	ReleaseJobBuildXcodeIOS        = "build-xcode-ios"
	ReleaseJobPublishForgePackages = "publish-forge-packages"
	ReleaseJobPublishMavenCentral  = "publish-maven-central"
	ReleaseJobPublishXcodeIOS      = "publish-xcode-ios"
	ReleaseJobPublishGooglePlay    = "publish-google-play"
	ReleaseJobPublishContainers    = "publish-containers"
	ReleaseJobCargoContainerFirst  = "cargo-container-first"
	ReleaseJobGoContainerFirst     = "go-container-first"
	ReleaseJobSignImages           = "sign-images"
	ReleaseJobPromote              = "promote-images"
	ReleaseJobCreateRelease        = "create-release"
)

// ApplyJobResults fills the job results, stage plans and target results from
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
// It is the one list of what the summary reads; the orchestrator guard
// records the jobs and outputs by running it.
func (in *ReleaseSummaryInput) applyNeeds(result func(job string) string, output func(job, name string) string) error {
	in.PlanResult = result(ReleaseJobPlan)
	in.RequestResult = result(ReleaseJobRequest)
	in.PrepareChangelogResult = result(ReleaseJobPrepareChangelog)
	in.PrepareVersionFilesResult = result(ReleaseJobPrepareVersionFiles)
	in.VersionBumpResult = result(ReleaseJobVersionBump)
	in.ReleaseTagResult = result(ReleaseJobReleaseTag)
	in.AdmitSignerRunnerResult = result(ReleaseJobAdmitSignerRunner)
	in.BuildPlanJSON = output(ReleaseJobPlan, "build-stage-plan-json")
	in.PublishPlanJSON = output(ReleaseJobPlan, "publish-stage-plan-json")
	in.BuildResults = map[string]string{
		pipeline.TargetMaven:         result(ReleaseJobBuildMaven),
		pipeline.TargetNPM:           result(ReleaseJobBuildNPM),
		pipeline.TargetGradle:        result(ReleaseJobBuildGradle),
		pipeline.TargetGo:            result(ReleaseJobBuildGo),
		pipeline.TargetCargo:         result(ReleaseJobBuildCargo),
		pipeline.TargetGradleAndroid: result(ReleaseJobBuildGradleAndroid),
		pipeline.TargetXcodeIOS:      result(ReleaseJobBuildXcodeIOS),
	}
	in.PublishResults = map[string]string{
		pipeline.TargetForgePackages:       result(ReleaseJobPublishForgePackages),
		pipeline.TargetMavenCentral:        result(ReleaseJobPublishMavenCentral),
		pipeline.TargetXcodeIOS:            result(ReleaseJobPublishXcodeIOS),
		pipeline.TargetGooglePlay:          result(ReleaseJobPublishGooglePlay),
		pipeline.TargetContainers:          result(ReleaseJobPublishContainers),
		pipeline.TargetCargoContainerFirst: result(ReleaseJobCargoContainerFirst),
		pipeline.TargetGoContainerFirst:    result(ReleaseJobGoContainerFirst),
	}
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
