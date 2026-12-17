// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"time"

	"github.com/google/go-github/v91/github"
)

// DispatchSelfBuild pushes only the non-publication branch and waits for
// Actions to index the native gate before making the single dispatch request.
func (d *GitHubDriver) DispatchSelfBuild(ctx context.Context, repo Repo, source SelfBuildSource, vars map[string]string) (RunResult, error) {
	const branch = selfBuildBranch
	if !d.approvedGitHubOwner(repo) {
		return RunResult{}, ErrVerification
	}
	api := d.client.API()
	seed := githubSelfBuild{api: api, repo: repo, git: d.git}
	if err := seed.push(ctx, source, vars); err != nil {
		return RunResult{}, err
	}
	trigger := source.dispatch(35 * time.Minute)
	trigger.BaseBranch = branch
	if err := d.waitSelfBuildWorkflow(ctx, repo, trigger); err != nil {
		return RunResult{}, err
	}
	ref, _, err := api.Git.GetRef(ctx, repo.Owner, repo.Name, "heads/"+branch)
	if err != nil {
		return RunResult{}, err
	}
	if ref.GetObject().GetSHA() != source.SHA {
		return RunResult{}, fmt.Errorf("self-build branch moved before dispatch: %w", ErrVerification)
	}
	id, err := d.dispatchGitHubWorkflow(ctx, repo, false, trigger.Workflow, branch)
	if err != nil {
		return RunResult{}, err
	}
	run, err := d.WaitForRun(ctx, repo, trigger)
	if err == nil && run.ID != id {
		return RunResult{}, fmt.Errorf("unexpected self-build dispatch ID: %w", ErrVerification)
	}
	run.Repo, run.HeadSHA = repo, source.SHA

	return run, err
}

func (d *GitHubDriver) waitSelfBuildWorkflow(ctx context.Context, repo Repo, trigger Trigger) error {
	api := d.client.API()
	path := ".github/workflows/" + trigger.Workflow
	file, _, _, err := api.Repositories.GetContents(ctx, repo.Owner, repo.Name, path, &github.RepositoryContentGetOptions{Ref: trigger.HeadSHA})
	if err != nil {
		return fmt.Errorf("read self-build workflow at candidate commit: %w", err)
	}
	if !githubSourceFileAt(file, path) {
		return ErrVerification
	}
	// Allow the historical five minutes for Actions discovery only.
	deadline := time.Now().Add(5 * time.Minute)

	return observeLab(ctx, func() (bool, error) {
		index, resp, err := api.Actions.ListWorkflows(ctx, repo.Owner, repo.Name, &github.ListOptions{PerPage: 100})
		if err != nil {
			if workflowIndexPending(resp, deadline) {
				return false, nil
			}

			return false, err
		}

		return selfBuildIndexed(index, path, resp.NextPage == 0 && time.Now().Before(deadline))
	})
}

func selfBuildIndexed(index *github.Workflows, path string, pending bool) (bool, error) {
	for _, workflow := range index.Workflows {
		if workflow.GetPath() != path {
			continue
		}
		if workflow.GetState() != "active" {
			return false, fmt.Errorf("inactive self-build workflow: %w", ErrVerification)
		}

		return true, nil
	}
	if pending {
		return false, nil
	}

	return false, fmt.Errorf("candidate contains %s but Actions did not list it (listed=%d total=%d): %w",
		path, len(index.Workflows), index.GetTotalCount(), ErrVerification)
}

// SelfBuildJobs permits skipped PR-only jobs, unlike RunInventory.
func (d *GitHubDriver) SelfBuildJobs(ctx context.Context, run RunResult) ([]SelfBuildJob, error) {
	id, err := githubRunID(run)
	if err != nil {
		return nil, err
	}
	jobs, resp, err := d.client.API().Actions.ListWorkflowJobs(ctx, run.Repo.Owner, run.Repo.Name, id, &github.ListWorkflowJobsOptions{Filter: githubAll})
	if err != nil {
		return nil, err
	}
	if !completeGitHubJobs(jobs, resp) {
		return nil, ErrVerification
	}
	var executed []SelfBuildJob
	for _, job := range jobs.Jobs {
		if !completedGitHubJob(job, id, run.HeadSHA) || job.GetRunAttempt() != 1 {
			return nil, ErrVerification
		}
		if job.GetConclusion() != jobSkipped {
			executed = append(executed, SelfBuildJob{
				ID: job.GetID(), Name: job.GetName(), Status: job.GetConclusion(),
				FailureReason: githubSelfBuildFailure(job),
			})
		}
	}

	return executed, nil
}

func githubSelfBuildFailure(job *github.WorkflowJob) string {
	if job.GetConclusion() != conclusionFailure {
		return ""
	}
	for _, step := range job.Steps {
		if step.GetConclusion() != conclusionFailure {
			continue
		}
		// GitHub can derive step names from commands. Only echo fixed gate labels.
		switch name := step.GetName(); name {
		case "Set up job", "Set up Go", "Install pinned test tools", "Build this checkout",
			"Run unit tests", "Run CLI smoke tests", "Replay fuzz seed corpora",
			"Vet Go packages", "Check the built binary":
			return fmt.Sprintf("step %d: %s", step.GetNumber(), name)
		default:
			return fmt.Sprintf("step %d", step.GetNumber())
		}
	}

	return fmt.Sprintf("no failed step reported (%d steps)", len(job.Steps))
}
