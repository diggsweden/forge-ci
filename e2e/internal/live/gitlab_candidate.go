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

const (
	// CandidateCheckpoint is the child-only gate between publishing and signing.
	CandidateCheckpoint = "Recovery: candidate checkpoint"
)

// CandidateRelease retains the original child and successful preparation IDs.
type CandidateRelease struct {
	InterruptedRelease
	prepared map[string]int64
}

// CandidateReceipt always reads the original publisher, including after retry.
func (d *GitLabDriver) CandidateReceipt(ctx context.Context, stop CandidateRelease) ([]byte, error) {
	endpoint := fmt.Sprintf("%s/jobs/%d/artifacts/_release-images/dist/release-images.json", stop.project, stop.prepared[imagePublisher])

	return labGetBytes(ctx, d.client, endpoint, 1<<20)
}

// WaitCandidate waits for the fixture's runner, not just a mutable staging tag.
func (d *GitLabDriver) WaitCandidate(ctx context.Context, repo Repo, trigger Trigger) (CandidateRelease, error) {
	request, requestErr := d.releaseRequest(ctx, repo, trigger)
	stop := CandidateRelease{InterruptedRelease: request}
	if requestErr != nil {
		return stop, fmt.Errorf("candidate request %s parent=%s: %w", trigger.Tag, stop.Parent.ID, requestErr)
	}
	err := observeLab(ctx, func() (bool, error) {
		index, err := d.indexedPipelineJobs(ctx, stop.project, stop.pipeline(), stop.Parent.HeadSHA)
		if err != nil {
			return false, err
		}
		gate, err := candidateGateJob(index)
		if err != nil || gate.Status != gitlabRunning || gate.Runner.ID == 0 {
			return false, err
		}
		if err = checkCheckpointRunner(gate, index[imageBuilder], restrictedRunnerTags(d.endpoint)); err != nil {
			return false, err
		}
		stop.Job = gate.ID
		stop.prepared, err = candidatePreparation(index)
		if err != nil {
			return false, err
		}
		trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", stop.project, gate.ID), 1<<20)

		return gitlabCheckpoint(trace, fmt.Sprintf("CANDIDATE_READY:%s:%d:END", trigger.HeadSHA, gate.ID)), err
	})

	if err != nil {
		return stop, fmt.Errorf("candidate parent=%s child=%d: %w", stop.Parent.ID, stop.Child, err)
	}

	return stop, nil
}

// The full route check binds the image build to the project's exclusive
// registration. Neither checkpoint attempt may have used that registration.
func checkCheckpointRunner(gate, builder handoffJob, ordinary []string) error {
	if gate.Optional || ordinary == nil || !gate.assignedTo(slices.Sorted(slices.Values(ordinary))) ||
		builder.Runner.ID <= 0 || gate.Runner.ID == builder.Runner.ID {
		return fmt.Errorf("checkpoint %d optional=%t runner=%d tags=%v builder=%d: %w", gate.ID, gate.Optional, gate.Runner.ID, gate.Tags, builder.Runner.ID, ErrVerification)
	}

	return nil
}

func candidateGateJob(index map[string]handoffJob) (handoffJob, error) {
	for _, job := range index {
		if job.dispatchedAfterBuild() || job.Status == gitlabFailed || job.Status == gitlabCanceled {
			return handoffJob{}, fmt.Errorf("before candidate checkpoint %s job=%d status=%s reason=%s: %w",
				job.Name, job.ID, job.Status, job.failureCode(), ErrVerification)
		}
	}
	gate := index[CandidateCheckpoint]
	if gate.ID == 0 || gate.Optional || gate.Status == conclusionSuccess || gate.Status == jobSkipped {
		return gate, fmt.Errorf("expected mandatory checkpoint, job=%d status=%s: %w", gate.ID, gate.Status, ErrVerification)
	}

	return gate, nil
}

func candidatePreparation(index map[string]handoffJob) (map[string]int64, error) {
	ids := make(map[string]int64)
	for name, job := range index {
		if strings.HasPrefix(name, "Prepare:") || strings.HasPrefix(name, "Images:") || strings.HasPrefix(name, "Build:") {
			if job.Status != conclusionSuccess || job.Optional || job.Runner.ID == 0 {
				return nil, fmt.Errorf("unfinished %s: %w", name, ErrVerification)
			}
			ids[name] = job.ID
		}
	}
	for _, name := range []string{releaseChangelogJob, releasePrepareJob, releaseFilesJob, "Build: go", "Images: plan", imageBuilder, imagePublisher} {
		if ids[name] <= 0 {
			return nil, fmt.Errorf("missing %s: %w", name, ErrVerification)
		}
	}

	return ids, nil
}

// CancelCandidate cancels the whole child. Retrying just the checkpoint would not test
// GitLab's selection of jobs to rerun after pipeline cancellation.
func (d *GitLabDriver) CancelCandidate(ctx context.Context, stop CandidateRelease, trigger Trigger) (CandidateRelease, error) {
	active, readErr := d.requestChild(ctx, stop.InterruptedRelease)
	if readErr != nil {
		return stop, readErr
	}
	if active.Status != gitlabRunning {
		return stop, fmt.Errorf("expected running candidate child, got %s: %w", active.Status, ErrVerification)
	}
	if err := labSendJSON(ctx, d.client, http.MethodPost, stop.project+"/pipelines/"+stop.pipeline()+"/cancel", struct{}{}); err != nil {
		return stop, err
	}
	parent, err := d.canceledRelease(ctx, stop.Parent.Repo, trigger, stop.InterruptedRelease)
	if err != nil {
		return stop, err
	}
	stop.InterruptedRelease = parent
	_, child, err := d.releaseChild(ctx, stop.Parent.Repo, stop.Parent, gitlabCanceled)
	if err != nil {
		return stop, err
	}
	if child != stop.Child {
		return stop, fmt.Errorf("expected canceled child %d, got %d: %w", stop.Child, child, ErrVerification)
	}
	index, err := d.indexedPipelineJobs(ctx, stop.project, stop.pipeline(), stop.Parent.HeadSHA)
	if err != nil {
		return stop, err
	}
	if err := checkCanceledCandidate(index, stop.Job); err != nil {
		return stop, err
	}

	return stop, d.verifyEmpty(ctx, stop.project+"/releases")
}

func checkCanceledCandidate(index map[string]handoffJob, id int64) error {
	if gate := index[CandidateCheckpoint]; gate.ID != id || gate.Status != gitlabCanceled {
		return ErrVerification
	}
	for _, name := range []string{releaseSignJob, promotionJob, releasePublishJob, tidyJob} {
		job := index[name]
		if job.ID <= 0 || job.Runner.ID != 0 || job.Optional || (job.Status != gitlabCanceled && job.Status != jobSkipped) {
			return fmt.Errorf("expected blocked %s: %w", name, ErrVerification)
		}
	}

	return nil
}

// RetryCandidate retries the same child and verifies the new runner's trace.
func (d *GitLabDriver) RetryCandidate(ctx context.Context, stop CandidateRelease) error {
	if stop.Parent.Status != gitlabCanceled || stop.Job <= 0 {
		return ErrVerification
	}
	if err := d.ConfigureAuth(ctx, stop.Parent.Repo, nil, map[string]string{"FIXTURE_RETRY_OF": strconv.FormatInt(stop.Job, 10)}); err != nil {
		return err
	}
	if err := labSendJSON(ctx, d.client, http.MethodPost, stop.project+"/pipelines/"+stop.pipeline()+"/retry", struct{}{}); err != nil {
		return err
	}
	if err := d.waitRetryChild(ctx, stop.InterruptedRelease); err != nil {
		return err
	}

	return d.checkCandidateRetry(ctx, stop)
}

func (d *GitLabDriver) checkCandidateRetry(ctx context.Context, stop CandidateRelease) error {
	jobs, err := d.pipelineJobs(ctx, stop.project, stop.pipeline(), stop.Parent.HeadSHA)
	if err != nil {
		return err
	}
	current, retry, err := candidateAttempts(jobs, stop.Job, restrictedRunnerTags(d.endpoint))
	if err != nil {
		return err
	}
	if err = stop.checkPreparation(current); err != nil {
		return err
	}
	trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", stop.project, retry), 1<<20)
	if err != nil {
		return err
	}
	if !gitlabCheckpoint(trace, fmt.Sprintf("CANDIDATE_RETRIED:%s:%d:%d:END", stop.Parent.HeadSHA, stop.Job, retry)) {
		return ErrVerification
	}

	return nil
}

func (stop CandidateRelease) checkPreparation(current []handoffJob) error {
	index, err := pipelineJobIndex(current)
	if err != nil {
		return err
	}
	for name, id := range stop.prepared {
		if job := index[name]; job.ID != id || job.Status != conclusionSuccess {
			return fmt.Errorf("retry replaced %s job %d: %w", name, id, ErrVerification)
		}
	}

	return nil
}

// The canceled pipeline can also leave canceled, never-assigned downstream
// jobs. Require their replacements through the normal complete route check.
func candidateAttempts(jobs []handoffJob, expected int64, ordinary []string) ([]handoffJob, int64, error) {
	var current, canceled []handoffJob
	ids := make(map[int64]bool)
	for _, job := range jobs {
		if ids[job.ID] {
			return nil, 0, ErrVerification
		}
		ids[job.ID] = true
		if job.Status == gitlabCanceled {
			canceled = append(canceled, job)
		} else {
			current = append(current, job)
		}
	}
	first, err := pipelineJobIndex(canceled)
	if err != nil || !validCanceledAttempts(first, expected) {
		return nil, 0, ErrVerification
	}
	index, err := pipelineJobIndex(current)
	retry := index[CandidateCheckpoint]
	if err != nil || retry.Status != conclusionSuccess {
		return nil, 0, ErrVerification
	}
	for _, gate := range []handoffJob{first[CandidateCheckpoint], retry} {
		if err := checkCheckpointRunner(gate, index[imageBuilder], ordinary); err != nil {
			return nil, 0, err
		}
	}
	current = slices.DeleteFunc(current, func(job handoffJob) bool { return job.Name == CandidateCheckpoint })

	return current, retry.ID, nil
}

func validCanceledAttempts(first map[string]handoffJob, expected int64) bool {
	gate := first[CandidateCheckpoint]
	if expected != 0 && gate.ID != expected {
		return false
	}
	downstream := []string{releaseSignJob, promotionJob, releasePublishJob, tidyJob, releaseSummary, "Summary: release failed"}
	for name, job := range first {
		if name != CandidateCheckpoint && (job.Runner.ID != 0 || job.Optional || !slices.Contains(downstream, name)) {
			return false
		}
	}

	return true
}
