// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package report

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/app/gitlabrelease"
	appsummary "github.com/diggsweden/forge-ci/internal/app/summary"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/planfile"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
	"github.com/diggsweden/forge-ci/internal/domain/output"
	"github.com/diggsweden/forge-ci/internal/domain/projecttype"
	domainsummary "github.com/diggsweden/forge-ci/internal/domain/summary"
)

// readJSONInput honours the convention: inline JSON on its own, or
// read-from-file when only the path is set, or empty when neither.
func readJSONInput(inline, path string) (string, error) {
	if path != "" {
		data, err := os.ReadFile(path) //nolint:gosec // path is a CLI-flag value.
		if err != nil {
			return "", fmt.Errorf("read %q: %w", path, err)
		}

		return strings.TrimSpace(string(data)), nil
	}

	return inline, nil
}

func prCmd() *cli.Command {
	return &cli.Command{
		DisableSliceFlagSeparator: true,
		Name:                      "pr",
		Usage:                     "append the PR step-summary (quality table + run link)",
		Description: `EXAMPLE:
   forge-ci report pr --project-type maven --source-branch feature/x --actor octocat`,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "compact", Sources: cli.EnvVars("PR_COMPACT"), Usage: "show the check verdict and submitting change without the legacy metadata table"},
			&cli.BoolFlag{Name: "merge-request", Usage: "in compact mode, use GitLab merge request and pipeline labels; the report covers quality only"},
			&cli.IntFlag{Name: "pr-number", Sources: cli.EnvVars("PR_NUMBER"), Usage: "pull request number"},
			&cli.StringFlag{Name: "pr-url", Sources: cli.EnvVars("PR_URL"), Usage: "URL of the pull request"},
			&cli.StringFlag{Name: "pr-author", Sources: cli.EnvVars("PR_AUTHOR"), Usage: "author of the change, not the run actor"},
			&cli.StringFlag{Name: "source-repository", Sources: cli.EnvVars("PR_SOURCE_REPOSITORY"), Usage: "repository submitting the change"},
			&cli.StringFlag{Name: "target-repository", Sources: cli.EnvVars("PR_TARGET_REPOSITORY"), Usage: "repository receiving the change"},
			&cli.StringFlag{Name: "target-branch", Sources: cli.EnvVars("PR_TARGET_BRANCH"), Usage: "branch receiving the change"},
			&cli.StringFlag{Name: "source-commit", Sources: cli.EnvVars("PR_SOURCE_COMMIT"), Usage: "head commit of the change, if distinct from the tested revision"},
			&cli.StringFlag{Name: "commits-base", Sources: cli.EnvVars("PR_COMMITS_BASE"), Usage: "in compact mode, list the commits the change adds to this revision"},
			&cli.StringFlag{Name: "commits-checkout", Sources: cli.EnvVars("PR_COMMITS_CHECKOUT"), Usage: "checkout to read the commits from; the working directory when empty"},
			&cli.StringFlag{Name: "nanolinter-job-url", Sources: cli.EnvVars("PR_NANOLINTER_JOB_URL"), Usage: "direct URL of the Nanolinter job, if available"},
			&cli.BoolFlag{Name: "results-unavailable", Sources: cli.EnvVars("PR_RESULTS_UNAVAILABLE"), Usage: "show that planned quality results could not be normalized"},
			&cli.StringFlag{Name: "project-type", Sources: cli.EnvVars("PROJECT_TYPE"), Usage: "primary ecosystem of the project (shown in the header)"},
			&cli.StringFlag{Name: "source-branch", Sources: cli.EnvVars("CI_BRANCH"), Usage: "PR source branch"},
			&cli.StringFlag{Name: "commit", Sources: cienv.Commit(), Usage: "commit SHA tested by CI"},
			&cli.StringFlag{Name: "actor", Sources: cienv.Actor(), Usage: "user who opened/updated the PR"},
			&cli.StringFlag{Name: "run-url", Sources: cienv.RunURL(), Usage: "URL of the CI run linked from the summary"}, //nolint:goconst // test fixture / generic identifier — extracting would explode setup boilerplate.
			&cli.StringFlag{Name: "quality-stage-result-json", Sources: cli.EnvVars("QUALITY_STAGE_RESULT_JSON"), Usage: "inline JSON of the quality-stage result table"},
			&cli.StringFlag{Name: "quality-stage-result-path", Sources: cli.EnvVars("QUALITY_STAGE_RESULT_PATH"), Usage: "path to the quality-stage result JSON file (alternative to inline)"},
			&cli.StringSliceFlag{Name: "job", Usage: "job outcome as \"Name=result\" (repeatable); lists these jobs in the status table instead of GitHub's stage targets, for GitLab and Forgejo"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			qsr, err := readJSONInput(
				cmd.String("quality-stage-result-json"),
				cmd.String("quality-stage-result-path"),
			)
			if err != nil {
				return err
			}

			jobs, err := domainsummary.ParseJobRows(cmd.StringSlice("job"))
			if err != nil {
				return err
			}

			change := compactChange(cmd)
			if change != nil {
				change.Commits = changeCommits(ctx, cmd)
			}

			return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
				return appsummary.PRSummary(ctx, d.SummarySink, appsummary.PRSummaryInput{
					Change:                 change,
					ProjectType:            cmd.String("project-type"),
					Branch:                 cmd.String("source-branch"),
					Commit:                 cmd.String("commit"),
					Actor:                  cmd.String("actor"),
					RunURL:                 cmd.String("run-url"),
					QualityStageResultJSON: qsr,
					Jobs:                   jobs,
				})
			})
		},
	}
}

// changeCommits reads the commits of the change from the checkout. The list
// is extra information: when the range cannot be read, the summary is
// written without it and the log says why.
func changeCommits(ctx context.Context, cmd *cli.Command) []domaingit.Commit {
	base := cmd.String("commits-base")
	if base == "" {
		return nil
	}

	head := cmd.String("source-commit")
	if head == "" {
		head = cmd.String("commit")
	}

	repo := git.New()

	if dir := cmd.String("commits-checkout"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			slog.Warn("pr summary: leaving the commit list out", "checkout", dir, "err", err)

			return nil
		}

		repo.Dir = abs
	}

	commits, err := repo.CommitRange(ctx, base, head)
	if err != nil {
		slog.Warn("pr summary: leaving the commit list out", "base", base, "head", head, "err", err)

		return nil
	}

	return commits
}

// prNumber renders a pull request number for the summary; none is empty.
func prNumber(number int) string {
	if number <= 0 {
		return ""
	}

	return strconv.Itoa(number)
}

func compactChange(cmd *cli.Command) *appsummary.PRChange {
	if !cmd.Bool("compact") {
		return nil
	}

	return &appsummary.PRChange{
		Number: prNumber(cmd.Int("pr-number")), URL: cmd.String("pr-url"), Author: cmd.String("pr-author"),
		SourceRepository: cmd.String("source-repository"), TargetRepository: cmd.String("target-repository"),
		TargetBranch: cmd.String("target-branch"), SourceCommit: cmd.String("source-commit"),
		NanolinterURL: cmd.String("nanolinter-job-url"), ResultsUnavailable: cmd.Bool("results-unavailable"),
		MergeRequest: cmd.Bool("merge-request"),
	}
}

// planScopeRelease is the plan-file scope of `report release`.
const planScopeRelease = "report release"

// The stage result tables both the release and the dev summary read.
const (
	flagBuildStageResultJSON   = "build-stage-result-json"
	flagPublishStageResultJSON = "publish-stage-result-json"
)

func releaseCmd() *cli.Command {
	return &cli.Command{
		DisableSliceFlagSeparator: true,
		Name:                      "release",
		Usage:                     "append the release step-summary: the verdict, where it failed and the next step, then the jobs and links",
		Description: `GitHub's release orchestrator hands its summary job's needs over as
--job-results (JOB_RESULTS), a {job:{result,outputs}} map of only the
results and outputs read: each job's result, the stage plans and the stage
calls' result-json come from there. Each per-job flag stays an override,
taken from the command line only: set, it replaces that job's value, and no
variable or plan entry can rewrite a row. GitLab and Forgejo name their own
jobs with --job instead. The other flags may also be fed from the
$FORGE_CI_PLAN plan file (flag > plan > env > default).

EXAMPLE:
   forge-ci report release --tag v1.2.3 --release-branch main \
     --job "Build: release files=success"`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "tag", Sources: planfile.Chain(planScopeRelease, "tag", cienv.ReleaseTag()), Usage: "release tag (e.g. v1.2.3)"},
			&cli.StringFlag{Name: "release-branch", Sources: planfile.Vars(planScopeRelease, "release-branch", "RELEASE_BRANCH"), Usage: "branch the release was cut from"},
			&cli.StringFlag{Name: "release-sha", Sources: planfile.Vars(planScopeRelease, "release-sha", "RELEASE_SHA"), Usage: "commit SHA the release was cut from"},
			&cli.StringFlag{Name: "release-actor", Sources: planfile.Vars(planScopeRelease, "release-actor", "RELEASE_ACTOR"), Usage: "user who triggered the release"},
			&cli.StringFlag{Name: "run-url", Sources: planfile.Chain(planScopeRelease, "run-url", cienv.RunURL()), Usage: "URL of the CI run linked from the summary"},
			&cli.StringFlag{Name: "create-release-result", Usage: "outcome of the create-release step (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "setup-result", Usage: "outcome of the engine build (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "plan-result", Usage: "outcome of the release plan job (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "request-result", Usage: "outcome of the release request check (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "release-tag-result", Usage: "outcome of the final tag check (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "build-stage-plan-json", Usage: "inline JSON of the build-stage plan; a planned target stays listed when skipped; overrides --job-results"},
			&cli.StringFlag{Name: "publish-stage-plan-json", Usage: "inline JSON of the publish-stage plan; a planned target stays listed when skipped; overrides --job-results"},
			&cli.StringFlag{Name: "job-results", Sources: planfile.Vars(planScopeRelease, "job-results", "JOB_RESULTS"), Usage: "JSON {job:{result,outputs}} map of the GitHub release orchestrator's jobs in needs' shape, holding only the fields read: their results, stage plans and stage results; a per-job flag overrides its value"},
			&cli.StringFlag{Name: "failed-at", Sources: planfile.Vars(planScopeRelease, "failed-at"), Usage: "the failure, when the caller knows the release failed but not which job did"},
			&cli.StringFlag{Name: "sign-images-result", Usage: "outcome of the image sign-images job (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "promote-final-result", Usage: "outcome of the first promotion rung, the release (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "promote-dev-result", Usage: "outcome of the dev promotion rung (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "promote-staging-result", Usage: "outcome of the staging promotion rung (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "promote-release-result", Usage: "outcome of the production promotion rung (success/failure/skipped); overrides --job-results"},
			&cli.StringFlag{Name: "promote-result", Usage: "outcome of the promotion call; a failure no rung reported fails the release; overrides --job-results"},
			&cli.BoolFlag{Name: "promote-ladder", Usage: "the promotion call climbs dev, staging and production after the release rung; overrides --job-results"},
			&cli.StringFlag{Name: "prepare-stage-result", Usage: "outcome of the prepare-stage call; a failure before its summary reported fails the release; overrides --job-results"},
			&cli.StringFlag{Name: "build-stage-result", Usage: "outcome of the build-stage call; a failure before its summary reported fails the release; overrides --job-results"},
			&cli.StringFlag{Name: "publish-stage-result", Usage: "outcome of the publish-stage call; a failure before its summary reported fails the release; overrides --job-results"},
			&cli.StringFlag{Name: "prepare-stage-result-json", Usage: "inline JSON of the prepare-stage result table; overrides --job-results"},
			&cli.StringFlag{Name: flagBuildStageResultJSON, Usage: "inline JSON of the build-stage result table; overrides --job-results"},
			&cli.StringFlag{Name: flagPublishStageResultJSON, Usage: "inline JSON of the publish-stage result table; overrides --job-results"},
			&cli.StringSliceFlag{Name: "job", Usage: "job outcome as \"Name=result\" (repeatable); lists these jobs in the status table instead of GitHub's stage targets, for GitLab and Forgejo"},
			&cli.StringFlag{Name: "planned-jobs-file", Usage: "path to planned-jobs file (GitLab release summary); derives --job entries in Go instead of bash"},
			&cli.BoolFlag{Name: "images-enabled", Usage: "with --planned-jobs-file: whether container release images ran"},
			&cli.StringFlag{Name: "arm64-tags-json", Usage: "with --planned-jobs-file: JSON array of arm64 runner tags (empty/[] omits arm64 image build)"},
			&cli.StringFlag{Name: "base-stages", Usage: "with --planned-jobs-file: base image stages enabled for this release"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			rawJobs := cmd.StringSlice("job")
			if plannedFile := cmd.String("planned-jobs-file"); plannedFile != "" {
				derived, err := gitlabrelease.SelectSummaryJobs(gitlabrelease.SummaryJobsInput{
					PlannedJobsFile: plannedFile,
					ImagesEnabled:   cmd.Bool("images-enabled"),
					Arm64TagsJSON:   cmd.String("arm64-tags-json"),
					BaseStages:      cmd.String("base-stages"),
				})
				if err != nil {
					return err
				}

				rawJobs = append(rawJobs, derived...)
			}

			jobs, err := domainsummary.ParseJobRows(rawJobs)
			if err != nil {
				return err
			}

			annotator := deps.Annotator(cmd)

			return deps.FromCmd(ctx, cmd, func(dependencies *deps.Deps) error {
				in := appsummary.ReleaseSummaryInput{
					FailedAt: cmd.String("failed-at"),
					Annotate: func(title, message string) {
						annotator.ErrorAt(output.Annotation{Title: title}, "%s", message)
					},
					ReleaseVersion: cmd.String("tag"),
					ReleaseBranch:  cmd.String("release-branch"),
					ReleaseSHA:     cmd.String("release-sha"),
					ReleaseActor:   cmd.String("release-actor"),
					RunURL:         cmd.String("run-url"),
					Jobs:           jobs,
					URLs:           dependencies.WebURLBuilder(),
					ServerURL:      cienv.ServerURLOf(cmd),
					Repository:     cienv.RepositoryOf(cmd),
				}
				if err := in.ApplyJobResults(cmd.String("job-results")); err != nil {
					return err
				}

				overrideReleaseJobResults(cmd, &in)

				return appsummary.ReleaseSummary(ctx, dependencies.SummarySink, in)
			})
		},
	}
}

// overrideReleaseJobResults lets a per-job flag, from the command line only,
// replace the value --job-results gave.
func overrideReleaseJobResults(cmd *cli.Command, in *appsummary.ReleaseSummaryInput) {
	for name, field := range map[string]*string{
		"setup-result": &in.SetupResult, "plan-result": &in.PlanResult, "request-result": &in.RequestResult,
		"release-tag-result": &in.ReleaseTagResult, "build-stage-plan-json": &in.BuildPlanJSON,
		"publish-stage-plan-json": &in.PublishPlanJSON, "prepare-stage-result": &in.PrepareStageResult,
		"prepare-stage-result-json": &in.PrepareStageJSON, "build-stage-result": &in.BuildStageResult,
		flagBuildStageResultJSON: &in.BuildStageJSON, "publish-stage-result": &in.PublishStageResult,
		flagPublishStageResultJSON: &in.PublishStageJSON, "sign-images-result": &in.SignImagesResult,
		"promote-result": &in.PromoteResult, "promote-final-result": &in.PromoteFinalResult,
		"promote-dev-result": &in.PromoteDevResult, "promote-staging-result": &in.PromoteStagingResult,
		"promote-release-result": &in.PromoteReleaseResult, "create-release-result": &in.CreateReleaseResult,
	} {
		if cmd.IsSet(name) {
			*field = cmd.String(name)
		}
	}

	if cmd.IsSet("promote-ladder") {
		in.PromoteLadder = cmd.Bool("promote-ladder")
	}
}

func snapshotReleaseCmd() *cli.Command {
	return &cli.Command{
		Name:  "snapshot-release",
		Usage: "append the snapshot-release step-summary (job results, versioned packages, image digests, and links)",
		Description: `EXAMPLE:
   forge-ci report snapshot-release --project-type npm --release-sha abc1234`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "project-type", Sources: cli.EnvVars("PROJECT_TYPE"), Usage: "primary ecosystem (drives the npm-install snippet in the summary)"},
			&cli.StringFlag{Name: "release-ref", Sources: cli.EnvVars("RELEASE_REF"), Usage: "git ref the snapshot-release was cut from"},
			&cli.StringFlag{Name: "release-sha", Sources: cli.EnvVars("RELEASE_SHA"), Usage: "commit SHA the snapshot-release was cut from"},
			&cli.StringFlag{Name: "release-actor", Sources: cli.EnvVars("RELEASE_ACTOR"), Usage: "user who triggered the snapshot-release"},
			&cli.StringFlag{Name: "run-url", Sources: cienv.RunURL(), Usage: "URL of the CI run linked from the summary"},
			&cli.StringFlag{Name: flagBuildStageResultJSON, Sources: cli.EnvVars("BUILD_STAGE_RESULT_JSON"), Usage: "inline JSON of the dev-build stage result table"},
			&cli.StringFlag{Name: flagPublishStageResultJSON, Sources: cli.EnvVars("PUBLISH_STAGE_RESULT_JSON"), Usage: "inline JSON of the dev-publish stage result table"},
			&cli.StringFlag{Name: "snapshot-artifacts-json", Sources: cli.EnvVars("SNAPSHOT_ARTIFACTS_JSON"), Usage: "inline JSON listing the snapshot artifacts shown in the summary"},
			&cli.StringFlag{Name: "snapshot-image-result", Sources: cli.EnvVars("SNAPSHOT_IMAGE_RESULT"), Usage: "snapshot image job result (success, failure, cancelled, skipped)"},
			&cli.StringFlag{Name: "container-images-json", Sources: cli.EnvVars("CONTAINER_IMAGES_JSON"), Usage: "source-bound snapshot image receipt inventory"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(dependencies *deps.Deps) error {
				return appsummary.SnapshotReleaseSummary(ctx, dependencies.SummarySink, os.Stderr, appsummary.SnapshotReleaseSummaryInput{
					ProjectType:           projecttype.Type(cmd.String("project-type")),
					ReleaseRef:            cmd.String("release-ref"),
					ReleaseSHA:            cmd.String("release-sha"),
					ReleaseActor:          cmd.String("release-actor"),
					ReleaseRepository:     cienv.RepositoryOf(cmd),
					RunURL:                cmd.String("run-url"),
					BuildStageJSON:        cmd.String(flagBuildStageResultJSON),
					PublishStageJSON:      cmd.String(flagPublishStageResultJSON),
					SnapshotArtifactsJSON: cmd.String("snapshot-artifacts-json"),
					SnapshotImageResult:   cmd.String("snapshot-image-result"),
					ContainerImagesJSON:   cmd.String("container-images-json"),
					URLs:                  dependencies.WebURLBuilder(),
					ServerURL:             cienv.ServerURLOf(cmd),
				})
			})
		},
	}
}
