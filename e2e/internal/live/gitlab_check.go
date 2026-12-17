// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

type builderRegistration struct {
	ID          int64  `json:"id"`
	Status      string `json:"status"`
	Paused      *bool  `json:"paused"`
	Description string `json:"description"`
}

func (b builderRegistration) active(profile labcontract.JobProfile) bool {
	name, ok := labcontract.GitLabRegistrationName(profile)

	return ok && b.Description == name && b.ID > 0 && b.Paused != nil && !*b.Paused && b.Status == "online"
}

// ProjectBuilder resolves the exclusive route through the scratch project's
// own runner list. The expected description catches an unrelated runner
// claiming the route. Only the numeric ID is compared with assignments.
func (d *GitLabDriver) ProjectBuilder(ctx context.Context, repo Repo) (int64, error) {
	return d.projectRunner(ctx, repo, BuildTags(d.endpoint, releaseContainer), labcontract.JobProfileKanikoUserns)
}

// ProjectBuildahRunner resolves the privileged registration before dispatch.
func (d *GitLabDriver) ProjectBuildahRunner(ctx context.Context, repo Repo) (int64, error) {
	return d.projectRunner(ctx, repo, BuildahTags(d.endpoint), labcontract.JobProfilePrivileged)
}

func (d *GitLabDriver) projectRunner(ctx context.Context, repo Repo, tags []string, profile labcontract.JobProfile) (int64, error) {
	if repo.ID <= 0 || len(tags) == 0 || strings.Contains(strings.Join(tags, ""), ",") {
		return 0, ErrMissingInput
	}
	var registrations []builderRegistration
	query := url.Values{"tag_list": {strings.Join(tags, ",")}, "per_page": {"100"}}
	endpoint := fmt.Sprintf("%s/projects/%d/runners?%s", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, query.Encode())
	if err := labGetJSON(ctx, d.client, endpoint, &registrations); err != nil {
		return 0, fmt.Errorf("list project runners for %v: %w", tags, err)
	}
	if len(registrations) != 1 {
		return 0, fmt.Errorf("expected one exclusive builder for %v, got %d registrations: %w", tags, len(registrations), ErrVerification)
	}
	builder := registrations[0]
	if !builder.active(profile) {
		return 0, fmt.Errorf("registration %d does not match the active lab builder profile: %w", builder.ID, ErrVerification)
	}

	return builder.ID, nil
}

// VerifyBuilderRoute binds both assignments to the pushed revision and
// returns the ordinary registration for the evidence log.
func (d *GitLabDriver) VerifyBuilderRoute(ctx context.Context, run RunResult, builder int64) (int64, error) {
	current, err := d.ProjectBuilder(ctx, run.Repo)
	if err != nil {
		return 0, err
	}
	if current != builder {
		return 0, fmt.Errorf("builder registration changed from %d to %d: %w", builder, current, ErrVerification)
	}
	var jobs []checkJob
	endpoint := fmt.Sprintf("%s/projects/%d/pipelines/%s/jobs?include_retried=true&per_page=100", strings.TrimRight(d.endpoint.APIBaseURL, "/"), run.Repo.ID, run.ID)
	if err := labGetJSON(ctx, d.client, endpoint, &jobs); err != nil {
		return 0, err
	}

	return builderAssignments(jobs, run, builder, restrictedRunnerTags(d.endpoint), BuildTags(d.endpoint, releaseContainer))
}

func builderAssignments(jobs []checkJob, run RunResult, builder int64, ordinary, build []string) (int64, error) {
	if len(jobs) != 2 || jobs[0].ID == jobs[1].ID {
		return 0, fmt.Errorf("expected two distinct original routing jobs: %w", ErrVerification)
	}
	control, candidate := jobs[0], jobs[1]
	if control.Name == "builder" {
		control, candidate = candidate, control
	}
	if !control.matches(run, "ordinary", slices.Sorted(slices.Values(ordinary))) ||
		!candidate.matches(run, "builder", slices.Sorted(slices.Values(build))) {
		return 0, fmt.Errorf("routing jobs did not match pipeline %s at %s: %w", run.ID, run.HeadSHA, ErrVerification)
	}
	if candidate.Runner.ID != builder || control.Runner.ID == builder {
		return 0, fmt.Errorf("ordinary=%d builder=%d, expected exclusive registration %d: %w", control.Runner.ID, candidate.Runner.ID, builder, ErrVerification)
	}

	return control.Runner.ID, nil
}

// VerifyDevelopmentRefs checks that development has no release side effects.
func (d *GitLabDriver) VerifyDevelopmentRefs(ctx context.Context, repo Repo, branches map[string]string) error {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	if err := d.waitForHeads(ctx, project+"/repository/branches", branches); err != nil {
		return err
	}

	return d.verifyEmpty(ctx, project+"/repository/tags", project+"/releases")
}

// RustArtifacts checks the smoke marker and downloads the archive from the same job ID.
func (d *GitLabDriver) RustArtifacts(ctx context.Context, run RunResult, tags []string, marker string) (map[string][]byte, error) {
	if len(tags) == 0 {
		return nil, ErrVerification
	}
	job, err := d.checkJobURL(ctx, run, "rust-development", tags)
	if err != nil {
		return nil, err
	}
	if err = d.verifyTraceMarker(ctx, job, marker); err != nil {
		return nil, err
	}
	body, err := labGetBytes(ctx, d.client, job+"/artifacts", rustArchiveLimit)
	if err != nil {
		return nil, err
	}

	return ReadRustArchive(body, run.HeadSHA)
}

// SingleJobLog verifies a standalone job, including the pipeline revision
// and runner route. The trace is for assertions only and must not be logged.
func (d *GitLabDriver) SingleJobLog(ctx context.Context, run RunResult, name string, tags ...string) (string, error) {
	project := d.projectURL(run.Repo)
	jobs, err := d.indexedPipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return "", err
	}
	job := jobs[name]
	if len(jobs) != 1 || !job.ranOn(slices.Sorted(slices.Values(tags))) {
		return "", fmt.Errorf("expected one successful %s job on the selected route: %w", name, ErrVerification)
	}

	return labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, job.ID), 8<<20)
}

// VerifyJobMarker checks a successful check component job without exporting its trace.
func (d *GitLabDriver) VerifyJobMarker(ctx context.Context, run RunResult, name, marker string, tags []string) error {
	job, err := d.checkJobURL(ctx, run, name, tags)
	if err != nil {
		return err
	}

	return d.verifyTraceMarker(ctx, job, marker)
}

// VerifyBuildahProbe binds both component jobs to the same registration seen before dispatch.
func (d *GitLabDriver) VerifyBuildahProbe(ctx context.Context, run RunResult, builder int64, marker string) error {
	current, err := d.ProjectBuildahRunner(ctx, run.Repo)
	if err != nil {
		return err
	}
	if current != builder {
		return fmt.Errorf("privileged registration changed from %d to %d: %w", builder, current, ErrVerification)
	}
	job, err := d.componentJobURL(ctx, run, "buildah-probe", BuildahTags(d.endpoint), conclusionSuccess, builder)
	if err != nil {
		return err
	}

	return d.verifyTraceMarker(ctx, job, marker)
}

func (d *GitLabDriver) verifyTraceMarker(ctx context.Context, job, marker string) error {
	trace, err := labGetText(ctx, d.client, job+"/trace", 8<<20)
	if err != nil {
		return err
	}
	if marker == "" || !strings.Contains(trace, marker) {
		return ErrVerification
	}

	return nil
}

type checkJob struct {
	handoffJob
	Pipeline struct {
		ID  int64  `json:"id"`
		SHA string `json:"sha"`
	} `json:"pipeline"`
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

func (job checkJob) matches(run RunResult, name string, tags []string) bool {
	return job.Name == name && job.ranOn(tags) && job.belongsTo(run.ID, run.HeadSHA)
}

func (job checkJob) belongsTo(pipeline, sha string) bool {
	return job.ID > 0 && job.Pipeline.ID > 0 && strconv.FormatInt(job.Pipeline.ID, 10) == pipeline &&
		sha != "" && job.Pipeline.SHA == sha && job.Commit.ID == sha
}

func (d *GitLabDriver) checkJobURL(ctx context.Context, run RunResult, name string, tags []string) (string, error) {
	return d.componentJobURL(ctx, run, name, tags, conclusionSuccess, 0)
}

func (d *GitLabDriver) componentJobURL(ctx context.Context, run RunResult, name string, tags []string, status string, runner int64) (string, error) {
	project := d.projectURL(run.Repo)
	jobs, err := d.indexedPipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return "", err
	}
	if len(jobs) != 2 {
		return "", fmt.Errorf("expected two check component jobs: %w", ErrVerification)
	}
	producer, profile := jobs[name], jobs["Restricted job profile"]
	want := slices.Sorted(slices.Values(tags))
	if !producer.matchesComponent(profile, status, want) {
		return "", fmt.Errorf("unexpected check jobs, revision or routes: %w", ErrVerification)
	}
	if runner != 0 && (producer.Runner.ID != runner || profile.Runner.ID != runner) {
		return "", fmt.Errorf("check runner=%d profile runner=%d, expected registration %d: %w", producer.Runner.ID, profile.Runner.ID, runner, ErrVerification)
	}

	return fmt.Sprintf("%s/jobs/%d", project, producer.ID), nil
}

func (job handoffJob) matchesComponent(profile handoffJob, status string, tags []string) bool {
	return job.ID != profile.ID && job.Status == status && !job.Optional && job.assignedTo(tags) && profile.ranOn(tags)
}

// VerifyQualityGate binds the finding to the check job and the unchanged
// fixture branches to the single-parent commit pushed for this MR.
func (d *GitLabDriver) VerifyQualityGate(ctx context.Context, run RunResult, trigger Trigger, tags []string, reason string) error {
	status := conclusionSuccess
	if reason != "" {
		status = gitlabFailed
	}
	job, err := d.componentJobURL(ctx, run, "check", tags, status, 0)
	if err != nil {
		return err
	}
	if reason != "" {
		trace, err := labGetText(ctx, d.client, job+"/trace", 8<<20)
		if err != nil {
			return err
		}
		if !strings.Contains(trace, reason) {
			return fmt.Errorf("missing finding in failed check job: %w", ErrVerification)
		}
	}

	return d.verifyReviewRefs(ctx, run, trigger)
}

func (d *GitLabDriver) verifyReviewRefs(ctx context.Context, run RunResult, trigger Trigger) error {
	var head struct {
		ID      string   `json:"id"`
		Parents []string `json:"parent_ids"`
	}
	if err := labGetJSON(ctx, d.client, d.projectURL(run.Repo)+"/repository/commits/"+run.HeadSHA, &head); err != nil {
		return err
	}
	if head.ID != run.HeadSHA || len(head.Parents) != 1 || head.Parents[0] == "" || head.Parents[0] == head.ID {
		return ErrVerification
	}

	return d.VerifyDevelopmentRefs(ctx, run.Repo, map[string]string{trigger.BaseBranch: head.Parents[0], trigger.Branch: head.ID})
}
