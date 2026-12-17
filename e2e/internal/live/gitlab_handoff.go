// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

type handoffJob struct {
	ArtifactsFile struct {
		Size     int64  `json:"size"`
		Filename string `json:"filename"`
	} `json:"artifacts_file"`
	Tags   []string `json:"tag_list"`
	Runner struct {
		ID int64 `json:"id"`
	} `json:"runner"`
	Optional      bool   `json:"allow_failure"`
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	FailureReason string `json:"failure_reason"`
}

const jobSkipped = "skipped"

// Restrict retained diagnostics to known GitLab reason codes.
func (job handoffJob) failureCode() string {
	switch job.FailureReason {
	case "script_failure", "runner_system_failure", "stuck_or_timeout_failure", "job_execution_timeout", "scheduler_failure":
		return job.FailureReason
	}

	return ""
}

func blockedJob(status string) bool { return status == "created" || status == jobSkipped }

func (job handoffJob) dispatchedAfterBuild() bool {
	stage, _, _ := strings.Cut(job.Name, ":")
	switch stage {
	case "Sign", "Promote", "Publish":
		return !blockedJob(job.Status) || job.Runner.ID != 0
	}

	return false
}

func (d *GitLabDriver) indexedPipelineJobs(ctx context.Context, project, pipeline, sha string) (map[string]handoffJob, error) {
	jobs, err := d.pipelineJobs(ctx, project, pipeline, sha)
	if err != nil {
		return nil, err
	}

	return pipelineJobIndex(jobs)
}

// The API includes retried jobs. Do not let response order select the
// successful attempt or let two stages share one job as evidence.
func pipelineJobIndex(jobs []handoffJob) (map[string]handoffJob, error) {
	byName := make(map[string]handoffJob, len(jobs))
	ids := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		if _, ok := byName[job.Name]; ok || job.Name == "" || job.ID <= 0 || ids[job.ID] {
			return nil, fmt.Errorf("ambiguous pipeline job %q id=%d: %w", job.Name, job.ID, ErrVerification)
		}
		byName[job.Name] = job
		ids[job.ID] = true
	}

	return byName, nil
}

func rejectedBuild(jobs []handoffJob) (int64, error) {
	byName, err := pipelineJobIndex(jobs)
	if err != nil {
		return 0, err
	}
	for _, job := range jobs {
		if job.dispatchedAfterBuild() {
			return 0, fmt.Errorf("publication job %s was %s: %w", job.Name, job.Status, ErrVerification)
		}
	}
	build := byName[releaseFilesJob]
	if build.ID <= 0 || build.Optional || build.Runner.ID <= 0 || build.Status != gitlabFailed ||
		byName["Sign: files and images"].ID <= 0 || byName[releasePublishJob].ID <= 0 {
		return 0, fmt.Errorf("missing failed build or blocked signer/publisher: %w", ErrVerification)
	}

	return build.ID, nil
}

// UnsignedHandoffEvidence follows the mirrored release bridge. A failed
// parent alone cannot prove which child job rejected the unsigned payload.
func (d *GitLabDriver) UnsignedHandoffEvidence(ctx context.Context, repo Repo, run RunResult) (string, error) {
	project, child, err := d.releaseChild(ctx, repo, run, gitlabFailed)
	if err != nil {
		return "", err
	}

	jobs, err := d.pipelineJobs(ctx, project, strconv.FormatInt(child, 10), run.HeadSHA)
	if err != nil {
		return "", err
	}

	return d.handoffTrace(ctx, project, jobs, repo)
}

func (d *GitLabDriver) releaseChild(ctx context.Context, repo Repo, run RunResult, status string) (string, int64, error) {
	return d.pipelineChild(ctx, repo, run, "release", status)
}

func (d *GitLabDriver) pipelineChild(ctx context.Context, repo Repo, run RunResult, name, status string) (string, int64, error) {
	base := strings.TrimRight(d.endpoint.APIBaseURL, "/") + "/projects/"
	project := fmt.Sprintf("%s%d", base, repo.ID)
	var bridges []releaseBridge
	if err := labGetJSON(ctx, d.client, project+"/pipelines/"+run.ID+"/bridges?per_page=100", &bridges); err != nil {
		return "", 0, err
	}
	if len(bridges) != 1 || bridges[0].Name != name {
		return "", 0, fmt.Errorf("expected one %s bridge: %w", name, ErrVerification)
	}
	child := bridges[0].Child
	if child == nil || child.ID <= 0 || child.Project != repo.ID || child.SHA != run.HeadSHA || child.Status != status {
		return "", 0, fmt.Errorf("unexpected %s child: %w", name, ErrVerification)
	}

	return project, child.ID, nil
}

// Jobs belong to the request SHA even when they check out a prepared
// release or a snapshot branch. Parent and child share that SHA, not an ID.
func (d *GitLabDriver) pipelineJobs(ctx context.Context, project, pipeline, sha string) ([]handoffJob, error) {
	var rows []checkJob
	endpoint := project + "/pipelines/" + pipeline + "/jobs?include_retried=true&per_page=100"
	if err := labGetJSON(ctx, d.client, endpoint, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(rows) >= 100 {
		return nil, ErrVerification
	}
	jobs := make([]handoffJob, len(rows))
	for i, row := range rows {
		if !row.belongsTo(pipeline, sha) {
			return nil, fmt.Errorf("job %d does not match pipeline %s at %s: %w", row.ID, pipeline, sha, ErrVerification)
		}
		jobs[i] = row.handoffJob
	}

	return jobs, nil
}

// VerifiedReleaseBuild returns the unique release files job after verifying
// the child pipeline's actual assignments and declared routes.
func (d *GitLabDriver) VerifiedReleaseBuild(ctx context.Context, run RunResult, kind string) (int64, error) {
	build, _, err := d.verifiedReleaseJobs(ctx, run, kind)

	return build, err
}

func (d *GitLabDriver) releaseChildJobs(ctx context.Context, run RunResult) (string, []handoffJob, error) {
	project, child, err := d.releaseChild(ctx, run.Repo, run, conclusionSuccess)
	if err != nil {
		return "", nil, err
	}
	jobs, err := d.pipelineJobs(ctx, project, strconv.FormatInt(child, 10), run.HeadSHA)

	return project, jobs, err
}

// VerifiedBuildahReleaseBuild binds every build assignment to the privileged
// registration observed before dispatch and returns the release files job.
func (d *GitLabDriver) VerifiedBuildahReleaseBuild(ctx context.Context, run RunResult, before int64) (int64, error) {
	if before <= 0 || !run.Succeeded() {
		return 0, ErrVerification
	}
	_, jobs, err := d.releaseChildJobs(ctx, run)
	if err != nil {
		return 0, err
	}
	build := ReleaseBuildahTags(d.endpoint)
	if err = checkReleaseJobs(jobs, restrictedRunnerTags(d.endpoint), build, releaseContainer); err != nil {
		return 0, err
	}
	current, err := d.ProjectBuildahRunner(ctx, run.Repo)
	if err != nil {
		return 0, err
	}
	if current != before {
		return 0, fmt.Errorf("privileged registration changed from %d to %d: %w", before, current, ErrVerification)
	}
	if err = checkBuilderIdentity(jobs, before, build); err != nil {
		return 0, err
	}
	files, _, err := releaseHandoffIDs(jobs)

	return files, err
}

func (d *GitLabDriver) verifiedReleaseJobs(ctx context.Context, run RunResult, kind string) (int64, int64, error) {
	project, jobs, err := d.releaseChildJobs(ctx, run)
	if err != nil {
		return 0, 0, err
	}

	if run.Status == gitlabCanceled && run.Conclusion == gitlabCanceled {
		switch kind {
		case "go":
			jobs, err = d.retriedFiles(ctx, project, run.HeadSHA, jobs)
		case releaseContainer:
			jobs, _, err = candidateAttempts(jobs, 0, restrictedRunnerTags(d.endpoint))
		}
		if err != nil {
			return 0, 0, err
		}
	}

	return d.verifiedHandoffIDs(ctx, run.Repo, jobs, kind)
}

func (d *GitLabDriver) verifiedHandoffIDs(ctx context.Context, repo Repo, jobs []handoffJob, kind string) (int64, int64, error) {
	ordinary, build := restrictedRunnerTags(d.endpoint), BuildTags(d.endpoint, kind)
	if err := checkReleaseJobs(jobs, ordinary, build, kind); err != nil {
		return 0, 0, err
	}
	if !slices.Equal(ordinary, build) {
		builder, err := d.ProjectBuilder(ctx, repo)
		if err != nil {
			return 0, 0, err
		}
		if err = checkBuilderIdentity(jobs, builder, build); err != nil {
			return 0, 0, err
		}
	}

	return releaseHandoffIDs(jobs)
}

func releaseHandoffIDs(jobs []handoffJob) (int64, int64, error) {
	var buildID, signID int64
	for _, job := range jobs {
		switch job.Name {
		case releaseFilesJob:
			buildID = job.ID
		case releaseSignJob:
			signID = job.ID
		}
	}

	if buildID == 0 || signID == 0 {
		return 0, 0, ErrVerification
	}

	return buildID, signID, nil
}

// ReleaseImageContext reads the exact overlay path, not a same-named dist file.
func (d *GitLabDriver) ReleaseImageContext(ctx context.Context, repo Repo, buildID int64, asset string) ([]byte, error) {
	if repo.ID <= 0 || buildID <= 0 || asset == "" || strings.ContainsAny(asset, "/\\?#%") || asset == "." || asset == ".." {
		return nil, ErrMissingInput
	}
	endpoint := fmt.Sprintf("%s/projects/%d/jobs/%d/artifacts/_release-build/image-context/dist/linux-amd64/%s",
		strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, buildID, asset)

	return labGetBytes(ctx, d.client, endpoint, 32<<20)
}

func checkBuilderIdentity(jobs []handoffJob, builder int64, build []string) error {
	tags := slices.Sorted(slices.Values(build))
	for _, job := range jobs {
		if job.ranOn(tags) != (job.Runner.ID == builder) {
			return fmt.Errorf("%s ran on %d, exclusive builder is %d: %w", job.Name, job.Runner.ID, builder, ErrVerification)
		}
	}

	return nil
}

const (
	releaseChangelogJob = "Prepare: changelog"
	releasePrepareJob   = "Prepare: release commit and tag"
	releasePublishJob   = "Publish: release"
	releaseSignJob      = "Sign: files and images"
	imagePublisher      = "Images: publish"
	imageBuilder        = "Images: build (amd64)"
	tidyJob             = "Publish: tidy up"
	releaseBase         = "base"
	releaseMaven        = "maven"
	releaseContainer    = "container"
)

// BuildTags keeps the ordinary and signing jobs off specialized builders.
// GitLab requires a tagged build route even for file-only releases.
func BuildTags(ep labcontract.Endpoint, kind string) []string {
	ordinary := restrictedRunnerTags(ep)
	if kind != releaseContainer && kind != releaseBase && len(ordinary) > 0 {
		return ordinary
	}

	return exclusiveTags(ep, labcontract.RoleRestricted, labcontract.JobProfileKanikoUserns)
}

// BuildahTags selects only the exclusive privileged Buildah route.
func BuildahTags(ep labcontract.Endpoint) []string {
	return exclusiveTags(ep, labcontract.RolePrivileged, labcontract.JobProfilePrivileged)
}

// ReleaseBuildahTags refuses a tagged ordinary route that the privileged
// runner could also match. GitLab requires every requested tag, in any order.
func ReleaseBuildahTags(ep labcontract.Endpoint) []string {
	ordinary, build := restrictedRunnerTags(ep), BuildahTags(ep)
	if ordinary == nil || len(build) == 0 {
		return nil
	}
	if len(ordinary) == 0 {
		return build
	}
	for _, tag := range ordinary {
		if !slices.Contains(build, tag) {
			return build
		}
	}

	return nil
}

func exclusiveTags(ep labcontract.Endpoint, role labcontract.Role, profile labcontract.JobProfile) []string {
	pool, ok := ep.Runners.Profile(role, labcontract.LinuxAMD64, profile)
	if !ok || !pool.Exclusive || len(pool.Tags) == 0 {
		return nil
	}

	return pool.Tags
}

func (job handoffJob) ranOn(tags []string) bool {
	return job.Status == conclusionSuccess && !job.Optional && job.assignedTo(tags)
}

func (job handoffJob) assignedTo(tags []string) bool {
	return job.Runner.ID > 0 && job.Tags != nil && slices.Equal(slices.Sorted(slices.Values(job.Tags)), tags)
}

func releaseRoutes(tags, build []string, kind string) map[string][]string {
	ordinary := slices.Sorted(slices.Values(tags))
	builder := slices.Sorted(slices.Values(build))
	required := map[string][]string{
		"Check: signing access": ordinary, "Check: publishing access": ordinary,
		"Check: release request": ordinary, "Check: consumer checks": builder,
		releaseChangelogJob: ordinary, releasePrepareJob: ordinary,
		releaseFilesJob: builder, releaseSignJob: ordinary,
		releasePublishJob: ordinary, "Summary: release": ordinary,
	}
	if kind == releaseContainer || kind == releaseBase {
		required["Check: registry access"] = ordinary
		required[promotionJob] = ordinary
		required[tidyJob] = ordinary
	}
	switch kind {
	case "go":
		required["Build: go"] = builder
	case releaseMaven, string(NPMPackages), "cargo":
		family := map[string]string{releaseMaven: "java", string(NPMPackages): "node", "cargo": "rust"}[kind]
		required["Prepare: version ("+family+")"] = ordinary
		required["Build: "+family] = builder
	case releaseContainer:
		required["Build: go"] = builder
		required["Images: plan"] = ordinary
		required[imageBuilder] = builder
		required[imagePublisher] = ordinary
	case releaseBase:
		for _, stage := range []string{releaseBase, "tools+debug"} {
			required["Images: base plan ("+stage+")"] = ordinary
			required["Images: base build ("+stage+", amd64)"] = builder
			required["Images: base publish ("+stage+")"] = ordinary
			required["Images: base sign and promote ("+stage+")"] = ordinary
		}
		required["Images: base parent (tools+debug)"] = ordinary
		required["Images: bases promoted"] = ordinary
	default:
		return nil
	}

	return required
}

func checkReleaseJobs(jobs []handoffJob, tags, build []string, kind string) error {
	if len(jobs) >= 100 || tags == nil || len(build) == 0 {
		return ErrVerification
	}

	routes := releaseRoutes(tags, build, kind)
	if len(routes) == 0 {
		return ErrVerification
	}
	for _, job := range jobs {
		if job.Name == "Summary: release failed" && job.Status == jobSkipped && job.Runner.ID == 0 {
			continue
		}
		if _, planned := routes[job.Name]; !planned {
			return fmt.Errorf("unplanned release job %q: %w", job.Name, ErrVerification)
		}
	}

	return checkJobRoutes(jobs, routes)
}

// These pipelines use an ordinary route and, when selected, an exclusive
// builder. A registration observed on both contradicts that exclusivity.
// Distinct IDs alone do not prove which registrations the lab manages.
func checkJobRoutes(jobs []handoffJob, routes map[string][]string) error {
	byName, err := pipelineJobIndex(jobs)
	if err != nil {
		return err
	}
	assigned := make(map[int64][]string)
	for name, want := range routes {
		job, ok := byName[name]
		if !ok {
			return fmt.Errorf("missing pipeline job %s: %w", name, ErrVerification)
		}
		if !job.ranOn(want) {
			return fmt.Errorf("pipeline job %s: status=%s runner=%d tags=%v: %w", job.Name, job.Status, job.Runner.ID, job.Tags, ErrVerification)
		}
		if previous, seen := assigned[job.Runner.ID]; seen && !slices.Equal(previous, want) {
			return fmt.Errorf("runner %d served incompatible routes %v and %v: %w", job.Runner.ID, previous, want, ErrVerification)
		}
		assigned[job.Runner.ID] = want
	}

	return nil
}

func (d *GitLabDriver) handoffTrace(ctx context.Context, project string, jobs []handoffJob, repo Repo) (string, error) {
	if repo.PublicationID <= 0 || repo.PublicationID == repo.ID {
		return "", ErrVerification
	}
	build, err := rejectedBuild(jobs)
	if err != nil {
		return "", err
	}
	for _, id := range []int64{repo.ID, repo.PublicationID} {
		base := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), id)
		if err := d.verifyEmpty(ctx, base+"/releases", base+"/packages", base+"/registry/repositories"); err != nil {
			return "", err
		}
	}

	return labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, build), 8<<20)
}
