// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/go-github/v91/github"
)

// ForkRun reads an approved public PR without creating a fork in a personal
// account. GitHub may omit pull_requests on a fork run, so bind both ends
// through the PR and the live fork's parent as well as the run's head SHA.
func (d *GitHubDriver) ForkRun(ctx context.Context, repo Repo, number int, id int64, head string) (*github.WorkflowRun, []*github.WorkflowJob, error) {
	if err := d.checkForkTarget(ctx, repo, number, id, head); err != nil {
		return nil, nil, err
	}
	pr, fork, err := d.publicForkPR(ctx, repo, number, head)
	if err != nil {
		return nil, nil, err
	}
	run, _, err := d.client.API().Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
	if err != nil {
		return nil, nil, err
	}
	if !matchesForkRun(run, id, pr) {
		return nil, nil, ErrVerification
	}
	if err = d.checkForkLink(ctx, repo, run, pr, fork); err != nil {
		return nil, nil, err
	}
	jobs, err := d.forkJobs(ctx, repo, id, head)
	if err != nil {
		return nil, nil, err
	}

	return run, jobs, nil
}

func (d *GitHubDriver) checkForkTarget(ctx context.Context, repo Repo, number int, id int64, head string) error {
	if !d.approvedGitHubOwner(repo) || repo.ID <= 0 ||
		!regexp.MustCompile(`^fci-[a-zA-Z0-9._-]+$`).MatchString(repo.Name) || number <= 0 || id <= 0 ||
		!regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(head) {
		return ErrMissingInput
	}

	return d.checkGitHubTarget(ctx, repo, "refs/heads/main", false)
}

func (d *GitHubDriver) publicForkPR(ctx context.Context, repo Repo, number int, head string) (*github.PullRequest, *github.Repository, error) {
	api := d.client.API()
	pr, _, err := api.PullRequests.Get(ctx, repo.Owner, repo.Name, number)
	if err != nil {
		return nil, nil, err
	}
	forkID := pr.GetHead().GetRepo().GetID()
	if !matchesForkPR(pr, number, repo.ID, head) {
		return nil, nil, ErrVerification
	}
	fork, _, err := api.Repositories.GetByID(ctx, forkID)
	if err != nil {
		return nil, nil, err
	}
	if fork.GetID() != forkID || !fork.GetFork() || fork.GetParent().GetID() != repo.ID || fork.Private == nil || fork.GetPrivate() {
		return nil, nil, ErrVerification
	}

	return pr, fork, nil
}

func (d *GitHubDriver) forkJobs(ctx context.Context, repo Repo, id int64, head string) ([]*github.WorkflowJob, error) {
	jobs, resp, err := d.client.API().Actions.ListWorkflowJobs(ctx, repo.Owner, repo.Name, id, &github.ListWorkflowJobsOptions{Filter: githubAll, PerPage: 100})
	if err != nil {
		return nil, err
	}
	if !completeGitHubJobs(jobs, resp) {
		return nil, ErrVerification
	}
	for _, job := range jobs.Jobs {
		if job.GetID() <= 0 || !completedGitHubJob(job, id, head) || job.GetRunAttempt() != 1 {
			return nil, ErrVerification
		}
	}

	return jobs.Jobs, nil
}

// ForkJobAnnotations reads the check linked by the observed Actions job.
// The check ID and the Actions job ID are separate provider identities.
func (d *GitHubDriver) ForkJobAnnotations(ctx context.Context, repo Repo, job *github.WorkflowJob) ([]*github.CheckRunAnnotation, error) {
	if !d.approvedGitHubOwner(repo) {
		return nil, ErrMissingInput
	}

	return githubJobAnnotations(ctx, d.client.API().Checks, repo, job)
}

func githubJobAnnotations(ctx context.Context, checks *github.ChecksService, repo Repo, job *github.WorkflowJob) ([]*github.CheckRunAnnotation, error) {
	if job.GetID() <= 0 {
		return nil, ErrMissingInput
	}
	id, err := forkCheckID(repo, job.GetCheckRunURL())
	if err != nil {
		return nil, err
	}
	rows, resp, err := checks.ListCheckRunAnnotations(ctx, repo.Owner, repo.Name, id, &github.ListOptions{PerPage: 100})
	if err != nil {
		return nil, err
	}
	if resp.NextPage != 0 {
		return nil, ErrVerification
	}

	return rows, nil
}

func forkCheckID(repo Repo, link string) (int64, error) {
	raw, ok := strings.CutPrefix(link, "https://api.github.com/repos/"+repo.Owner+"/"+repo.Name+"/check-runs/")
	id, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, ErrVerification
	}

	return id, nil
}

func matchesForkPR(pr *github.PullRequest, number int, repoID int64, head string) bool {
	forkID := pr.GetHead().GetRepo().GetID()

	return pr.GetNumber() == number && pr.GetBase().GetRepo().GetID() == repoID && pr.GetBase().GetRef() == defaultBranch &&
		pr.GetHead().GetSHA() == head && forkID > 0 && forkID != repoID && pr.GetHead().GetRef() != ""
}

func matchesForkRun(run *github.WorkflowRun, id int64, pr *github.PullRequest) bool {
	return run.GetID() == id && run.GetRunAttempt() == 1 && run.GetRepository().GetID() == pr.GetBase().GetRepo().GetID() &&
		run.GetHeadRepository().GetID() == pr.GetHead().GetRepo().GetID() && run.GetHeadSHA() == pr.GetHead().GetSHA() &&
		run.GetHeadBranch() == pr.GetHead().GetRef() && run.GetEvent() == string(TriggerPR) &&
		run.GetStatus() == githubCompleted && !run.GetCreatedAt().Before(pr.GetCreatedAt().Time)
}

func (d *GitHubDriver) checkForkLink(ctx context.Context, repo Repo, run *github.WorkflowRun, pr *github.PullRequest, fork *github.Repository) error {
	peers := run.GetPullRequests()
	if len(peers) == 0 {
		var resp *github.Response
		var err error
		peers, resp, err = d.client.API().PullRequests.List(ctx, repo.Owner, repo.Name, &github.PullRequestListOptions{
			State: githubAll, Base: defaultBranch, Head: fork.GetOwner().GetLogin() + ":" + pr.GetHead().GetRef(),
		})
		if err != nil {
			return err
		}
		if resp.NextPage != 0 {
			return ErrVerification
		}
	}
	if len(peers) != 1 || peers[0].GetNumber() != pr.GetNumber() {
		return ErrVerification
	}

	return nil
}
