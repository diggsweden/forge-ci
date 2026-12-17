// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"regexp"

	"github.com/google/go-github/v91/github"
)

// GitHubRuntimeEvidence is the live inventory of a disposable release producer.
type GitHubRuntimeEvidence struct {
	Run           *github.WorkflowRun
	Release       *github.RepositoryRelease
	DefaultBranch string
	Seed          *github.Commit
	Refs          []*github.Reference
	Jobs          []*github.WorkflowJob
	Artifacts     []*github.Artifact
}

var finalRuntimeRepo = regexp.MustCompile(`^fci-final-runtime-[a-z0-9][a-z0-9-]*$`)

// FinalRuntime reads the sole run and release, including skipped jobs. Unlike
// RunInventory, the producer may have more than one default page of artifacts.
func (d *GitHubDriver) FinalRuntime(ctx context.Context, repo Repo, runID int64) (*GitHubRuntimeEvidence, error) {
	if !d.approvedGitHubOwner(repo) ||
		!finalRuntimeRepo.MatchString(repo.Name) || repo.ID <= 0 || runID <= 0 {
		return nil, fmt.Errorf("invalid final runtime coordinates: %w", ErrVerification)
	}
	api := d.client.API()
	current, _, err := api.Repositories.Get(ctx, repo.Owner, repo.Name)
	if err != nil {
		return nil, fmt.Errorf("read runtime repository: %w", err)
	}
	run, err := d.runtimeRun(ctx, repo, current, runID)
	if err != nil {
		return nil, err
	}
	out := &GitHubRuntimeEvidence{Run: run, DefaultBranch: current.GetDefaultBranch()}
	if err := out.readRelease(ctx, api, repo); err != nil {
		return nil, err
	}
	if err := out.readActions(ctx, api, repo); err != nil {
		return nil, err
	}

	return out, nil
}

func (d *GitHubDriver) runtimeRun(ctx context.Context, repo Repo, current *github.Repository, runID int64) (*github.WorkflowRun, error) {
	runs, resp, err := d.client.API().Actions.ListRepositoryWorkflowRuns(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return nil, fmt.Errorf("list runtime runs: %w", err)
	}
	if resp == nil || resp.NextPage != 0 || runs.GetTotalCount() != 1 || len(runs.WorkflowRuns) != 1 || runs.WorkflowRuns[0].GetID() != runID {
		return nil, fmt.Errorf("expected only runtime run %d: %w", runID, ErrVerification)
	}
	run := runs.WorkflowRuns[0]
	for _, target := range []*github.Repository{current, run.GetRepository(), run.GetHeadRepository()} {
		if !matchesGitHubRepo(target, repo, githubTrialOrgID, false) {
			return nil, fmt.Errorf("runtime repository identity changed: %w", ErrVerification)
		}
	}

	return run, nil
}

func (out *GitHubRuntimeEvidence) readRelease(ctx context.Context, api *github.Client, repo Repo) error {
	releases, resp, err := api.Repositories.ListReleases(ctx, repo.Owner, repo.Name, &github.ListOptions{PerPage: 100})
	if err != nil {
		return fmt.Errorf("list runtime releases: %w", err)
	}
	if resp == nil || resp.NextPage != 0 || len(releases) != 1 {
		return fmt.Errorf("expected one runtime release: %w", ErrVerification)
	}
	out.Release = releases[0]
	refs, resp, err := api.Git.ListMatchingRefs(ctx, repo.Owner, repo.Name, "")
	if err != nil {
		return fmt.Errorf("list runtime refs: %w", err)
	}
	if resp == nil || resp.NextPage != 0 {
		return fmt.Errorf("incomplete runtime refs: %w", ErrVerification)
	}
	out.Refs = refs

	return out.readSeed(ctx, api, repo)
}

func (out *GitHubRuntimeEvidence) readSeed(ctx context.Context, api *github.Client, repo Repo) error {
	for _, ref := range out.Refs {
		if ref.GetRef() == "refs/heads/"+out.DefaultBranch {
			seed, _, err := api.Git.GetCommit(ctx, repo.Owner, repo.Name, ref.GetObject().GetSHA())
			if err != nil {
				return fmt.Errorf("read runtime default commit: %w", err)
			}
			out.Seed = seed

			break
		}
	}

	return nil
}

func (out *GitHubRuntimeEvidence) readActions(ctx context.Context, api *github.Client, repo Repo) error {
	opts := &github.ListOptions{PerPage: 100}
	jobs, resp, err := api.Actions.ListWorkflowJobsAttempt(ctx, repo.Owner, repo.Name, out.Run.GetID(), 1, opts)
	if err != nil {
		return fmt.Errorf("list runtime jobs: %w", err)
	}
	if !completeGitHubJobs(jobs, resp) {
		return fmt.Errorf("incomplete runtime jobs: %w", ErrVerification)
	}
	items, resp, err := api.Actions.ListWorkflowRunArtifacts(ctx, repo.Owner, repo.Name, out.Run.GetID(), opts)
	if err != nil {
		return fmt.Errorf("list runtime artifacts: %w", err)
	}
	if !completeGitHubArtifacts(items, resp) {
		return fmt.Errorf("incomplete runtime artifacts: %w", ErrVerification)
	}
	out.Jobs, out.Artifacts = jobs.Jobs, items.Artifacts

	return nil
}
