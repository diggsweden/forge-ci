// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-github/v91/github"
)

// Copies of the scratch repository share one cleanup order: writers, package,
// repository. Only the original repository handle authorizes deletion.
type githubScratch struct {
	repoID  int64
	actions *github.ActionsService
	pkg     *ScratchPackage
}

func (s *githubScratch) beforeDelete(ctx context.Context, t *testing.T, repo Repo) error {
	t.Helper()
	inspect, stop := context.WithTimeout(ctx, time.Minute)
	err := s.observeScratchRuns(inspect, t, repo)
	stop()
	if s.pkg == nil {
		if err != nil {
			return fmt.Errorf("run inventory before cleanup: %w", err)
		}

		return nil
	}
	if err == nil {
		err = s.pkg.cleanup(ctx)
	}
	if err != nil {
		return fmt.Errorf("package %s id=%d unresolved: %w", repo.Name, s.pkg.id, err)
	}

	return nil
}

type scratchAttempt struct {
	number   int
	terminal bool
}

// Inspect the whole disposable repository even when a push or dispatch
// response was lost. GitHub cancellation addresses a run, not an attempt;
// never cancel a possibly newer attempt based on an earlier observation.
func (s *githubScratch) observeScratchRuns(ctx context.Context, t *testing.T, repo Repo) error {
	t.Helper()
	seen := map[int64]scratchAttempt{}
	// A failed push or dispatch can precede indexing, even if earlier runs
	// are already complete. Allow the same discovery window as workflow polling.
	var discovery time.Time
	if t.Failed() {
		discovery = time.Now().Add(30 * time.Second)
	}
	for {
		discovered := !time.Now().Before(discovery)
		runs, resp, err := s.actions.ListRepositoryWorkflowRuns(ctx, repo.Owner, repo.Name, nil)
		if err != nil {
			return err
		}
		if !completeGitHubRuns(runs, resp) {
			return ErrVerification
		}
		settled, err := s.scratchRunsSettled(ctx, t, repo, runs.WorkflowRuns, seen)
		if err != nil || settled && discovered {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("unsettled GitHub run inventory: %w", ctx.Err())
		case <-time.After(3 * time.Second):
		}
	}
}

func completeGitHubRuns(runs *github.WorkflowRuns, resp *github.Response) bool {
	return resp != nil && resp.NextPage == 0 && runs != nil && runs.TotalCount != nil && runs.GetTotalCount() == len(runs.WorkflowRuns)
}

func (s *githubScratch) scratchRunsSettled(ctx context.Context, t *testing.T, repo Repo, runs []*github.WorkflowRun, seen map[int64]scratchAttempt) (bool, error) {
	t.Helper()
	current := make(map[int64]bool)
	pending := false
	for _, run := range runs {
		id, attempt := run.GetID(), run.GetRunAttempt()
		last := seen[id]
		if !validScratchRun(run, repo.ID) || current[id] || attempt < last.number {
			return false, ErrVerification
		}
		current[id] = true
		if run.GetStatus() != githubCompleted {
			seen[id] = scratchAttempt{number: attempt}
			pending = true

			continue
		}
		if !last.terminal || last.number != attempt {
			if err := s.observeScratchJobs(ctx, t, repo, run); err != nil {
				return false, err
			}
			seen[id] = scratchAttempt{number: attempt, terminal: true}
		}
	}

	return !pending && len(current) == len(seen), nil
}

func validScratchRun(run *github.WorkflowRun, repoID int64) bool {
	return run.GetID() > 0 && run.GetRunAttempt() > 0 && run.GetRepository().GetID() == repoID && run.GetHeadSHA() != ""
}

func (s *githubScratch) observeScratchJobs(ctx context.Context, t *testing.T, repo Repo, run *github.WorkflowRun) error {
	t.Helper()
	id, attempt := run.GetID(), int64(run.GetRunAttempt())
	jobs, resp, err := s.actions.ListWorkflowJobsAttempt(ctx, repo.Owner, repo.Name, id, attempt, &github.ListOptions{PerPage: 100})
	if err != nil {
		return err
	}
	if !completeGitHubJobs(jobs, resp) || run.GetConclusion() == "" {
		return ErrVerification
	}
	seen := map[int64]bool{}
	for _, job := range jobs.Jobs {
		if !terminalGitHubJob(job, id, attempt, run.GetHeadSHA()) || seen[job.GetID()] {
			return fmt.Errorf("unexpected job in run %d attempt %d: %w", id, attempt, ErrVerification)
		}
		seen[job.GetID()] = true
		if job.GetConclusion() != conclusionSuccess {
			t.Logf("repository=%d run=%d attempt=%d terminal job=%d", repo.ID, id, attempt, job.GetID())
		}
	}
	t.Logf("repository=%d run=%d attempt=%d terminal jobs=%d", repo.ID, id, attempt, len(seen))

	return nil
}

func terminalGitHubJob(job *github.WorkflowJob, id, attempt int64, head string) bool {
	return completedGitHubJob(job, id, head) && job.GetRunAttempt() == attempt && job.GetID() > 0 && job.GetConclusion() != ""
}
