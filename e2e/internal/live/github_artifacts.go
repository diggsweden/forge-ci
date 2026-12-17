// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strconv"

	"codefloe.com/itiquette/forge-lab-contract/githubclient"
	"github.com/google/go-github/v91/github"
)

func githubRunID(run RunResult) (int64, error) {
	id, err := strconv.ParseInt(run.ID, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrVerification
	}

	return id, nil
}

// RunInventory returns the complete inventory of a small first-attempt run.
func (d *GitHubDriver) RunInventory(ctx context.Context, run RunResult) ([]*github.WorkflowJob, []*github.Artifact, error) {
	return runInventory(ctx, d.client.API().Actions, run)
}

func runInventory(ctx context.Context, api *github.ActionsService, run RunResult) ([]*github.WorkflowJob, []*github.Artifact, error) {
	id, err := githubRunID(run)
	if err != nil {
		return nil, nil, err
	}
	jobs, jobResp, err := api.ListWorkflowJobs(ctx, run.Repo.Owner, run.Repo.Name, id, &github.ListWorkflowJobsOptions{Filter: githubAll})
	if err != nil {
		return nil, nil, err
	}
	items, artifactResp, err := api.ListWorkflowRunArtifacts(ctx, run.Repo.Owner, run.Repo.Name, id, nil)
	if err != nil {
		return nil, nil, err
	}
	if !completeGitHubJobs(jobs, jobResp) || !completeGitHubArtifacts(items, artifactResp) {
		return nil, nil, fmt.Errorf("incomplete GitHub inventory: %w", ErrVerification)
	}
	for _, job := range jobs.Jobs {
		if !completedGitHubJob(job, id, run.HeadSHA) || job.GetRunAttempt() != 1 || job.GetConclusion() != conclusionSuccess {
			return nil, nil, fmt.Errorf("unexpected GitHub job %d (%s): %w", job.GetID(), job.GetName(), ErrVerification)
		}
	}

	return jobs.Jobs, items.Artifacts, nil
}

// GitHubArtifact reads a bounded archive using the contract's repository binding.
func (d *GitHubDriver) GitHubArtifact(ctx context.Context, run RunResult, item *github.Artifact) ([]byte, error) {
	return d.githubArtifact(ctx, run, item, false)
}

// GitHubPrivateArtifact downloads a verified artifact from a private scratch repo.
func (d *GitHubDriver) GitHubPrivateArtifact(ctx context.Context, run RunResult, item *github.Artifact) ([]byte, error) {
	return d.githubArtifact(ctx, run, item, true)
}

func (d *GitHubDriver) githubArtifact(ctx context.Context, run RunResult, item *github.Artifact, private bool) ([]byte, error) {
	id, err := githubRunID(run)
	if err != nil {
		return nil, err
	}
	bind := d.client.ReadArtifacts
	if private {
		bind = d.client.ReadPrivateArtifacts
	}
	reader, err := bind(ctx, run.Repo.Name, run.Repo.ID)
	if err != nil {
		return nil, err
	}
	stream, _, err := reader.OpenExactArtifact(ctx, githubclient.ExactArtifact{
		RunID: id, ArtifactID: item.GetID(), HeadRepositoryID: run.Repo.ID, HeadSHA: run.HeadSHA, Name: item.GetName(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	data, err := io.ReadAll(stream)
	if err != nil || int64(len(data)) != item.GetSizeInBytes() || fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != item.GetDigest() {
		return nil, fmt.Errorf("GitHub artifact %d changed or unreadable: %w", item.GetID(), ErrVerification)
	}

	return data, nil
}
