// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"context"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/go-github/v91/github"
)

// Inputs and limits for the hosted runner verification.
const (
	// GitHubLendingRunEnv selects the exact pilot workflow run to verify.
	GitHubLendingRunEnv    = "FORGE_CI_LIVE_LENDING_RUN_ID"
	GitHubLendingCommitEnv = "FORGE_CI_LIVE_LENDING_COMMIT"
	GitHubLendingWorkerEnv = "FORGE_CI_LIVE_LENDING_WORKER_ID"
	GitHubLendingRepoEnv   = "FORGE_CI_LIVE_LENDING_REPO"
	githubLendingOwner     = "hanklankorg"
	githubLendingRepo      = "runner-lender-pilot"
	githubLendingPath      = ".github/workflows/lend-runner.yml"
	githubLendingLinuxJob  = "Lend one linux/amd64 runner"
)

var githubLendingSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
var githubPrivateLendingRepo = regexp.MustCompile(`^runner-lender-private-[a-z0-9]+$`)

// GitHubLendingReceipt identifies the dispatched job and its disposable runner.
type GitHubLendingReceipt struct {
	runID, workerID int64
	commit, repo    string
}

// ReadGitHubLendingReceipt reads and validates the expected pilot run identity.
func ReadGitHubLendingReceipt(getenv func(string) string) (GitHubLendingReceipt, error) {
	runID, err := strconv.ParseInt(getenv(GitHubLendingRunEnv), 10, 64)
	if err != nil || runID <= 0 {
		return GitHubLendingReceipt{}, fmt.Errorf("%s must be the positive workflow run ID from the pilot dispatch: %w", GitHubLendingRunEnv, errs.ErrUsage)
	}

	workerID, err := strconv.ParseInt(getenv(GitHubLendingWorkerEnv), 10, 64)
	if err != nil || workerID <= 0 {
		return GitHubLendingReceipt{}, fmt.Errorf("%s must be the positive GitHub Actions ID of the disposable worker: %w", GitHubLendingWorkerEnv, errs.ErrUsage)
	}

	commit := getenv(GitHubLendingCommitEnv)
	if !githubLendingSHA.MatchString(commit) {
		return GitHubLendingReceipt{}, fmt.Errorf("%s must be the full reviewed pilot workflow commit SHA: %w", GitHubLendingCommitEnv, errs.ErrUsage)
	}

	repo := getenv(GitHubLendingRepoEnv)
	if repo == "" {
		repo = githubLendingRepo
	} else if repo != githubLendingRepo && !githubPrivateLendingRepo.MatchString(repo) {
		return GitHubLendingReceipt{}, fmt.Errorf("%s must be a pilot repository name (without an owner): %w", GitHubLendingRepoEnv, errs.ErrUsage)
	}

	return GitHubLendingReceipt{runID: runID, workerID: workerID, commit: commit, repo: repo}, nil
}

// CheckGitHubLendingRun observes one already-dispatched attempt. The hosted
// context and receipt grant no authority to dispatch, rerun or cancel it.
func (trial *GitHubTrial) CheckGitHubLendingRun(receipt GitHubLendingReceipt) {
	tb := trial.tb
	tb.Helper()

	if !strings.EqualFold(trial.org, githubLendingOwner) {
		tb.Fatalf("lending evidence requires a hosted context for %s", githubLendingOwner)
	}

	ctx, cancel := context.WithTimeout(Context(tb), timeoutAPI)
	defer cancel()

	run, _, err := trial.api.Actions.GetWorkflowRunByID(ctx, githubLendingOwner, receipt.repo, receipt.runID)
	if err != nil {
		tb.Fatalf("read GitHub lending run %d: %v", receipt.runID, err)
	}

	if !receipt.matchesRun(run) {
		tb.Fatalf("GitHub lending run %d is not the successful first dispatch of the reviewed pilot workflow (status=%s conclusion=%s)", receipt.runID, run.GetStatus(), run.GetConclusion())
	}

	jobs, response, err := trial.api.Actions.ListWorkflowJobsAttempt(ctx, githubLendingOwner, receipt.repo, receipt.runID, 1, &github.ListOptions{PerPage: 100})
	if err != nil {
		tb.Fatalf("read GitHub lending jobs for run %d: %v", receipt.runID, err)
	}

	if !hasLendingJobs(response, jobs) {
		tb.Fatalf("GitHub lending run %d did not report exactly the inventory and loan jobs", receipt.runID)
	}

	var inventory, loan *github.WorkflowJob

	for _, job := range jobs.Jobs {
		switch job.GetName() {
		case "Verify approved runner availability":
			inventory = job
		case githubLendingLinuxJob:
			loan = job
		}
	}

	if !receipt.matchesInventory(inventory) || !receipt.matchesJob(loan) || inventory.GetID() == loan.GetID() {
		tb.Fatalf("GitHub lending run %d did not report a successful inventory gate and Linux loan on the expected worker", receipt.runID)
	}

	tb.Logf("GitHub run=%d attempt=1 inventory-job=%d loan-job=%d worker=%d result=success; Forgejo job and retirement evidence are separate", receipt.runID, inventory.GetID(), loan.GetID(), receipt.workerID)
}

func (receipt GitHubLendingReceipt) matchesRun(run *github.WorkflowRun) bool {
	return run.GetID() == receipt.runID && run.GetRunAttempt() == 1 && run.GetEvent() == EventWorkflowDispatch &&
		run.GetPath() == githubLendingPath && run.GetHeadSHA() == receipt.commit && run.GetStatus() == runCompleted && run.GetConclusion() == runSuccess
}

func (receipt GitHubLendingReceipt) matchesJob(job *github.WorkflowJob) bool {
	if job.GetID() <= 0 || job.GetRunID() != receipt.runID || job.GetRunAttempt() != 1 || job.GetRunnerID() != receipt.workerID ||
		job.GetName() != githubLendingLinuxJob || job.GetStatus() != runCompleted || job.GetConclusion() != runSuccess {
		return false
	}

	steps := []string{"Check the request", "Check Forgejo reachability without a registration token", "Fetch the lending script", "Lend this VM for one job"}

	next := 0
	for _, step := range job.Steps {
		if next < len(steps) && step.GetName() == steps[next] && step.GetStatus() == runCompleted && step.GetConclusion() == runSuccess {
			next++
		}
	}

	return next == len(steps)
}

func (receipt GitHubLendingReceipt) matchesInventory(job *github.WorkflowJob) bool {
	if job.GetID() <= 0 || job.GetRunID() != receipt.runID || job.GetRunAttempt() != 1 ||
		job.GetName() != "Verify approved runner availability" || job.GetStatus() != runCompleted || job.GetConclusion() != runSuccess {
		return false
	}

	for _, step := range job.Steps {
		if step.GetName() == "Require an online and idle approved runner" && step.GetStatus() == runCompleted && step.GetConclusion() == runSuccess {
			return true
		}
	}

	return false
}

func hasLendingJobs(response *github.Response, jobs *github.Jobs) bool {
	return response != nil && response.NextPage == 0 && jobs != nil && jobs.GetTotalCount() == 2 && len(jobs.Jobs) == 2
}
