// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

const releaseFilesJob = "Build: release files"

// InterruptedRelease retains the original parent verdict even if GitLab
// updates the mirrored bridge after the child job is retried.
type InterruptedRelease struct {
	Parent     RunResult
	Child, Job int64
	project    string
	request    string
}

func (s InterruptedRelease) pipeline() string { return strconv.FormatInt(s.Child, 10) }

// VerifyReleaseRetryHistory binds the completed delivery to the interrupted child.
func (d *GitLabDriver) VerifyReleaseRetryHistory(ctx context.Context, stop InterruptedRelease, final, tag string) error {
	if stop.request != "release-request/"+tag || stop.Child <= 0 {
		return ErrVerification
	}

	return d.verifyDelivery(ctx, stop.Parent, final, tag, deliveryHistory{retryChild: stop.Child})
}

func (d *GitLabDriver) filesMarker(ctx context.Context, project, sha string, first, retry int64) (bool, error) {
	id := first
	marker := fmt.Sprintf("FILES_READY:%s:%d:END", sha, first)
	if retry > 0 {
		id = retry
		marker = fmt.Sprintf("FILES_RETRIED:%s:%d:%d:END", sha, first, retry)
	}
	trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, id), 8<<20)

	return gitlabCheckpoint(trace, marker), err
}

// InterruptGoRelease cancels only the collection job in the request's
// mirrored child. Never repeat a cancellation with an uncertain outcome.
func (d *GitLabDriver) InterruptGoRelease(ctx context.Context, repo Repo, trigger Trigger) (InterruptedRelease, error) {
	stop, err := d.releaseRequest(ctx, repo, trigger)
	if err != nil {
		return stop, err
	}
	if err := d.waitFilesCheckpoint(ctx, &stop); err != nil {
		return stop, fmt.Errorf("release checkpoint in child %d: %w", stop.Child, err)
	}

	return d.cancelReleaseFiles(ctx, repo, trigger, stop)
}

func (d *GitLabDriver) releaseRequest(ctx context.Context, repo Repo, trigger Trigger) (InterruptedRelease, error) {
	var stop InterruptedRelease
	if trigger.Kind != TriggerTag || !strings.HasPrefix(trigger.Tag, "release-request/") || trigger.HeadSHA == "" ||
		repo.ID <= 0 || repo.PublicationID <= 0 || repo.PublicationID == repo.ID {
		return stop, ErrMissingInput
	}
	stop.project = fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	stop.request = trigger.Tag
	err := d.waitReleaseBridge(ctx, repo, trigger, &stop)

	return stop, err
}

func (d *GitLabDriver) waitReleaseBridge(ctx context.Context, repo Repo, trigger Trigger, stop *InterruptedRelease) error {
	return observeLab(ctx, func() (bool, error) {
		id, err := d.requestParent(ctx, stop.project, trigger)
		if err != nil || id == 0 {
			return false, err
		}
		stop.Parent = RunResult{ID: strconv.FormatInt(id, 10), Repo: repo, HeadSHA: trigger.HeadSHA}
		var bridges []releaseBridge
		if err := labGetJSON(ctx, d.client, stop.project+"/pipelines/"+stop.Parent.ID+"/bridges", &bridges); err != nil || len(bridges) == 0 {
			return false, err
		}
		if len(bridges) != 1 {
			return false, ErrVerification
		}
		if ready, err := bridges[0].observe(repo, trigger.HeadSHA, false); !ready || err != nil {
			return false, err
		}
		stop.Child = bridges[0].Child.ID
		if stop.Child == id {
			return false, ErrVerification
		}

		return true, nil
	})
}

func (d *GitLabDriver) cancelReleaseFiles(ctx context.Context, repo Repo, trigger Trigger, stop InterruptedRelease) (InterruptedRelease, error) {
	canceled, err := d.filesAction(ctx, stop, "cancel")
	if err != nil {
		return stop, err
	}
	if canceled != stop.Job {
		return stop, ErrVerification
	}
	stop, err = d.canceledRelease(ctx, repo, trigger, stop)
	if err != nil {
		return stop, err
	}

	return stop, d.checkInterrupted(ctx, stop)
}

func (d *GitLabDriver) canceledRelease(ctx context.Context, repo Repo, trigger Trigger, stop InterruptedRelease) (InterruptedRelease, error) {
	parent, err := d.WaitForRun(ctx, repo, trigger)
	if err != nil {
		return stop, err
	}
	if parent.ID != stop.Parent.ID || parent.Status != gitlabCanceled {
		return stop, fmt.Errorf("expected canceled parent %s, got %s (%s): %w", stop.Parent.ID, parent.ID, parent.Status, ErrVerification)
	}
	parent.Repo, parent.HeadSHA = repo, trigger.HeadSHA
	stop.Parent = parent

	return stop, nil
}

func (d *GitLabDriver) waitFilesCheckpoint(ctx context.Context, stop *InterruptedRelease) error {
	return observeLab(ctx, func() (bool, error) {
		index, err := d.indexedPipelineJobs(ctx, stop.project, stop.pipeline(), stop.Parent.HeadSHA)
		if err != nil {
			return false, err
		}
		job := index[releaseFilesJob]
		if job.ID == 0 || job.Optional || stopped(job.Status) || job.Status == conclusionSuccess {
			return false, ErrVerification
		}
		if job.Status != gitlabRunning || job.Runner.ID <= 0 {
			return false, nil
		}
		for _, name := range []string{releasePrepareJob, "Build: go"} {
			if index[name].Status != conclusionSuccess {
				return false, ErrVerification
			}
		}
		stop.Job = job.ID

		return d.filesMarker(ctx, stop.project, stop.Parent.HeadSHA, stop.Job, 0)
	})
}

func (d *GitLabDriver) filesAction(ctx context.Context, stop InterruptedRelease, action string) (int64, error) {
	var job checkJob
	url := fmt.Sprintf("%s/jobs/%d/%s", stop.project, stop.Job, action)
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, url, struct{}{}, &job); err != nil {
		return 0, err
	}
	if !job.belongsTo(stop.pipeline(), stop.Parent.HeadSHA) || job.Name != releaseFilesJob || job.Optional {
		return 0, ErrVerification
	}

	return job.ID, nil
}

func (d *GitLabDriver) checkInterrupted(ctx context.Context, stop InterruptedRelease) error {
	repo := stop.Parent.Repo
	project, child, err := d.releaseChild(ctx, repo, stop.Parent, gitlabCanceled)
	if err != nil {
		return err
	}
	if project != stop.project || child != stop.Child {
		return ErrVerification
	}
	index, err := d.indexedPipelineJobs(ctx, project, stop.pipeline(), stop.Parent.HeadSHA)
	if err != nil {
		return err
	}
	if err := checkCanceledJobs(index, stop.Job, BuildTags(d.endpoint, "go")); err != nil {
		return err
	}
	for _, id := range []int64{repo.ID, repo.PublicationID} {
		base := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), id)
		if err := d.verifyEmpty(ctx, base+"/releases", base+"/packages", base+"/registry/repositories"); err != nil {
			return err
		}
	}

	return nil
}

func checkCanceledJobs(index map[string]handoffJob, canceled int64, build []string) error {
	files := index[releaseFilesJob]
	tags := slices.Sorted(slices.Values(build))
	if files.ID != canceled || files.Status != gitlabCanceled || files.Optional || len(tags) == 0 || !files.assignedTo(tags) {
		return ErrVerification
	}
	for _, name := range []string{releaseSignJob, releasePublishJob, releaseSummary} {
		if job := index[name]; job.Status != jobSkipped || job.Runner.ID != 0 || job.Optional {
			return fmt.Errorf("expected skipped %s, got %s: %w", name, job.Status, ErrVerification)
		}
	}

	return nil
}

// RetryGoRelease opens the fixture gate without changing any Git ref and
// waits for the child, not for the already terminal parent.
func (d *GitLabDriver) RetryGoRelease(ctx context.Context, stop InterruptedRelease) (int64, error) {
	if err := d.checkInterrupted(ctx, stop); err != nil {
		return 0, err
	}
	if err := d.ConfigureAuth(ctx, stop.Parent.Repo, nil, map[string]string{"FIXTURE_RETRY_OF": strconv.FormatInt(stop.Job, 10)}); err != nil {
		return 0, err
	}
	retry, err := d.filesAction(ctx, stop, "retry")
	if err != nil {
		return 0, err
	}
	if retry == stop.Job {
		return 0, ErrVerification
	}
	if err = d.waitRetryChild(ctx, stop); err != nil {
		return 0, err
	}
	jobs, err := d.pipelineJobs(ctx, stop.project, stop.pipeline(), stop.Parent.HeadSHA)
	if err != nil {
		return 0, err
	}
	if err = checkCollectionAttempts(jobs, stop.Job, retry); err != nil {
		return 0, err
	}

	return retry, nil
}

func (d *GitLabDriver) waitRetryChild(ctx context.Context, stop InterruptedRelease) error {
	return observeLab(ctx, func() (bool, error) {
		child, err := d.requestChild(ctx, stop)
		if err != nil {
			return false, err
		}
		if child.Status == gitlabFailed || child.Status == jobSkipped {
			return false, fmt.Errorf("unexpected retry child %d (%s): %w", child.ID, child.Status, ErrVerification)
		}

		return child.Status == conclusionSuccess, nil
	})
}

func (d *GitLabDriver) requestChild(ctx context.Context, stop InterruptedRelease) (gitlabPipeline, error) {
	var child gitlabPipeline
	if err := labGetJSON(ctx, d.client, stop.project+"/pipelines/"+stop.pipeline(), &child); err != nil {
		return child, err
	}
	if child.ID != stop.Child || child.SHA != stop.Parent.HeadSHA || child.Source != gitlabChildSource || child.Ref != stop.request {
		return child, fmt.Errorf("child %d does not match request %s: %w", child.ID, stop.request, ErrVerification)
	}

	return child, nil
}

// Bind the entire attempt history to both POST responses. The independent
// release reader will check both traces, routes and the retry's artifacts.
func checkCollectionAttempts(jobs []handoffJob, first, retry int64) error {
	seen := map[int64]string{first: gitlabCanceled, retry: conclusionSuccess}
	for _, job := range jobs {
		if job.Name != releaseFilesJob {
			continue
		}
		if want, ok := seen[job.ID]; !ok || job.Status != want {
			return fmt.Errorf("unexpected collection attempt %d (%s): %w", job.ID, job.Status, ErrVerification)
		}
		delete(seen, job.ID)
	}
	if len(seen) != 0 {
		return fmt.Errorf("missing collection attempts: %w", ErrVerification)
	}

	return nil
}

// Only the interrupted scenario supplies a canceled parent. Require both
// trace frames to identify the same pair before excluding the superseded job.
func (d *GitLabDriver) retriedFiles(ctx context.Context, project, sha string, jobs []handoffJob) ([]handoffJob, error) {
	first, retry := collectionPair(jobs)
	if first <= 0 || retry <= 0 || first == retry {
		return nil, ErrVerification
	}
	for _, id := range []int64{0, retry} {
		ok, err := d.filesMarker(ctx, project, sha, first, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("missing release checkpoint for %d -> %d: %w", first, retry, ErrVerification)
		}
	}
	current := slices.DeleteFunc(jobs, func(job handoffJob) bool { return job.ID == first })
	if len(current) != len(jobs)-1 {
		return nil, ErrVerification
	}

	return current, nil
}

func collectionPair(jobs []handoffJob) (int64, int64) {
	var first, retry int64
	for _, job := range jobs {
		if job.Name != releaseFilesJob {
			continue
		}
		switch job.Status {
		case gitlabCanceled:
			if first != 0 || job.Optional || job.Runner.ID <= 0 {
				return 0, 0
			}
			first = job.ID
		case conclusionSuccess:
			retry = job.ID
		}
	}

	return first, retry
}
