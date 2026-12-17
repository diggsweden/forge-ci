// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"time"

	"github.com/google/go-github/v91/github"
)

// DraftHandoff identifies the producer and the two attempts consuming its output.
type DraftHandoff struct {
	Producer, Cancelled, Retry, Retained int64
	Artifact                             int64
	Digest                               string
}

// RetryGitHubDraft targets only the cancelled job, once. The second attempt
// must compare the original artifact with the already uploaded draft asset.
func (d *GitHubDriver) RetryGitHubDraft(ctx context.Context, repo Repo, trigger Trigger, checkpoint DraftCheckpoint) (DraftHandoff, error) {
	before, err := d.draftHandoff(ctx, repo, trigger, checkpoint, false)
	if err != nil {
		return DraftHandoff{}, err
	}
	if err = d.checkGitHubTarget(ctx, repo, "refs/heads/main", false); err != nil {
		return DraftHandoff{}, err
	}
	if _, err = d.client.API().Actions.RerunJobByID(ctx, repo.Owner, repo.Name, before.Cancelled); err != nil {
		return DraftHandoff{}, err
	}
	if err = d.waitDraftRetry(ctx, repo, trigger, checkpoint.Run); err != nil {
		return DraftHandoff{}, err
	}
	after, err := d.draftHandoff(ctx, repo, trigger, checkpoint, true)
	if err != nil {
		return DraftHandoff{}, err
	}
	before.Retry, before.Retained = after.Retry, after.Retained
	if before != after {
		return DraftHandoff{}, fmt.Errorf("retry replaced original job or artifact: %w", ErrVerification)
	}

	return after, nil
}

func matchesDraftRetry(run *github.WorkflowRun, repo Repo, trigger Trigger, id int64) bool {
	return (run.GetRunAttempt() == 1 || run.GetRunAttempt() == 2) &&
		run.GetID() == id && run.GetRepository().GetID() == repo.ID && run.GetHeadSHA() == trigger.HeadSHA &&
		run.GetHeadBranch() == trigger.Tag && run.GetPath() == ".github/workflows/"+trigger.Workflow && run.GetEvent() == trigger.actionsEvent()
}

func (d *GitHubDriver) waitDraftRetry(ctx context.Context, repo Repo, trigger Trigger, id int64) error {
	for {
		run, _, err := d.client.API().Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
		if err != nil {
			return err
		}
		if !matchesDraftRetry(run, repo, trigger, id) {
			return fmt.Errorf("draft retry identity changed: %w", ErrVerification)
		}
		if run.GetRunAttempt() == 2 && run.GetStatus() == githubCompleted {
			if run.GetConclusion() != conclusionSuccess {
				return fmt.Errorf("draft retry concluded %s: %w", run.GetConclusion(), ErrVerification)
			}

			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func (d *GitHubDriver) draftHandoff(ctx context.Context, repo Repo, trigger Trigger, checkpoint DraftCheckpoint, retried bool) (DraftHandoff, error) {
	run := checkpoint.Run
	actions := d.client.API().Actions
	jobs, resp, err := actions.ListWorkflowJobs(ctx, repo.Owner, repo.Name, run, &github.ListWorkflowJobsOptions{Filter: githubAll})
	if err != nil {
		return DraftHandoff{}, err
	}
	if !completeGitHubJobs(jobs, resp) {
		return DraftHandoff{}, fmt.Errorf("incomplete draft jobs: %w", ErrVerification)
	}
	result, err := draftJobs(jobs, run, trigger.HeadSHA, retried)
	if err != nil {
		return DraftHandoff{}, err
	}
	list, resp, err := actions.ListWorkflowRunArtifacts(ctx, repo.Owner, repo.Name, run, nil)
	if err != nil {
		return DraftHandoff{}, err
	}
	if !completeGitHubArtifacts(list, resp) || !validDelivery(list) {
		return DraftHandoff{}, fmt.Errorf("unexpected delivery archive: %w", ErrVerification)
	}
	artifact := list.Artifacts[0]
	result.Artifact, result.Digest = artifact.GetID(), artifact.GetDigest()
	releases, err := d.GitHubReleases(ctx, repo, trigger.Tag, trigger.HeadSHA)
	if err != nil {
		return DraftHandoff{}, err
	}
	tag, err := d.GitHubReleaseTag(ctx, repo, trigger.Tag, trigger.HeadSHA)
	if err != nil {
		return DraftHandoff{}, err
	}

	return result, checkpoint.Verify(releases, tag)
}

func validDelivery(list *github.ArtifactList) bool {
	if list.GetTotalCount() != 1 || len(list.Artifacts) != 1 {
		return false
	}
	artifact := list.Artifacts[0]

	return artifact.GetName() == "delivery" && !artifact.GetExpired() && artifact.GetID() > 0 && artifact.GetDigest() != ""
}

// Verify checks that the original draft and annotated tag survived together.
func (c DraftCheckpoint) Verify(releases []*github.RepositoryRelease, tagObject string) error {
	if tagObject != c.TagObject {
		return fmt.Errorf("annotated tag changed from %s to %s: %w", c.TagObject, tagObject, ErrVerification)
	}
	if len(releases) != 1 || releases[0].GetID() != c.Draft || !validDraft(releases[0], c.Run, c.Tag) {
		return fmt.Errorf("draft changed during interruption: %w", ErrVerification)
	}
	asset := releases[0].Assets[0]
	if asset.GetID() != c.Asset {
		return fmt.Errorf("expected uploaded payload.txt asset %d, got %d: %w", c.Asset, asset.GetID(), ErrVerification)
	}

	return nil
}

// VerifyDraftHistory checks the whole repository after publication, including
// runs outside the workflow and head filters used to discover the checkpoint.
func (d *GitHubDriver) VerifyDraftHistory(ctx context.Context, repo Repo, trigger Trigger, id int64) error {
	runs, resp, err := d.client.API().Actions.ListRepositoryWorkflowRuns(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return err
	}
	if !completeGitHubRuns(runs, resp) || !onlyDraftRetry(runs.WorkflowRuns, repo, trigger, id) {
		return fmt.Errorf("expected only successful attempt two of draft run %d: %w", id, ErrVerification)
	}

	return nil
}

func onlyDraftRetry(runs []*github.WorkflowRun, repo Repo, trigger Trigger, id int64) bool {
	return len(runs) == 1 && matchesDraftRetry(runs[0], repo, trigger, id) && runs[0].GetRunAttempt() == 2 &&
		runs[0].GetStatus() == githubCompleted && runs[0].GetConclusion() == conclusionSuccess
}

const draftProducer = "prepare"

func draftJobs(jobs *github.Jobs, run int64, head string, retried bool) (DraftHandoff, error) {
	var result DraftHandoff
	type role struct {
		name, conclusion string
		attempt          int64
	}
	want := map[role]*int64{
		{draftProducer, conclusionSuccess, 1}: &result.Producer,
		{"draft", "cancelled", 1}:             &result.Cancelled,
	}
	if retried {
		// GitHub projects the successful dependency into attempt two. The
		// producer itself rejects execution outside attempt one. Compare
		// artifact ID and digest across attempts, not the projected job ID.
		want[role{draftProducer, conclusionSuccess, 2}] = &result.Retained
		want[role{"draft", conclusionSuccess, 2}] = &result.Retry
	}
	if len(jobs.Jobs) != len(want) || jobs.GetTotalCount() != len(want) {
		return DraftHandoff{}, fmt.Errorf("draft jobs: got %d/%d, expected %d: %w", len(jobs.Jobs), jobs.GetTotalCount(), len(want), ErrVerification)
	}
	seen := map[int64]bool{}
	for _, job := range jobs.Jobs {
		id := job.GetID()
		if id <= 0 || seen[id] || !completedGitHubJob(job, run, head) {
			return DraftHandoff{}, fmt.Errorf("draft job %d (%s) duplicate=%t run=%d attempt=%d head=%s status=%s conclusion=%s: %w",
				id, job.GetName(), seen[id], job.GetRunID(), job.GetRunAttempt(), job.GetHeadSHA(), job.GetStatus(), job.GetConclusion(), ErrVerification)
		}
		seen[id] = true
		key := role{job.GetName(), job.GetConclusion(), job.GetRunAttempt()}
		if want[key] == nil {
			return DraftHandoff{}, fmt.Errorf("unexpected draft job %+v: %w", key, ErrVerification)
		}
		if !draftStepsMatch(job) {
			return DraftHandoff{}, fmt.Errorf("retry job %d: draft comparison did not pass (%d steps): %w", id, len(job.Steps), ErrVerification)
		}
		*want[key] = id
		delete(want, key)
	}

	return result, nil
}

func completedGitHubJob(job *github.WorkflowJob, run int64, head string) bool {
	return job.GetRunID() == run && job.GetHeadSHA() == head && job.GetStatus() == githubCompleted
}

func draftStepsMatch(job *github.WorkflowJob) bool {
	if job.GetRunAttempt() != 2 || job.GetName() == draftProducer {
		return true
	}
	for _, step := range job.Steps {
		if step.GetName() == "Verify surviving draft" {
			return step.GetConclusion() == conclusionSuccess
		}
	}

	return false
}
