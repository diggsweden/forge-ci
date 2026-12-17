// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/go-github/v91/github"
)

// DraftCheckpoint records the identities observed before cancellation.
type DraftCheckpoint struct {
	Run, Draft, Asset int64
	Tag, TagObject    string
}

// InterruptGitHubDraft cancels the original tag run after its first upload.
func (d *GitHubDriver) InterruptGitHubDraft(ctx context.Context, repo Repo, trigger Trigger) (DraftCheckpoint, error) {
	checkpoint, err := d.waitDraftUpload(ctx, repo, trigger)
	if err != nil {
		return DraftCheckpoint{}, err
	}
	if err = d.checkGitHubTarget(ctx, repo, "refs/heads/main", false); err != nil {
		return DraftCheckpoint{}, err
	}
	if err = d.cancelGitHubRun(ctx, repo, checkpoint.Run); err != nil {
		return DraftCheckpoint{}, err
	}
	result, err := d.WaitForRun(ctx, repo, trigger)
	if err != nil {
		return DraftCheckpoint{}, err
	}
	if result.ID != strconv.FormatInt(checkpoint.Run, 10) || result.Conclusion != "cancelled" {
		return DraftCheckpoint{}, fmt.Errorf("expected cancelled run %d: %w", checkpoint.Run, ErrVerification)
	}

	return checkpoint, nil
}

func (d *GitHubDriver) cancelGitHubRun(ctx context.Context, repo Repo, run int64) error {
	resp, err := d.client.API().Actions.CancelWorkflowRunByID(ctx, repo.Owner, repo.Name, run)
	var accepted *github.AcceptedError
	if err != nil && !errors.As(err, &accepted) {
		return err
	}
	if resp == nil || resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("cancellation not accepted: %w", ErrVerification)
	}

	return nil
}

func (d *GitHubDriver) waitDraftUpload(ctx context.Context, repo Repo, trigger Trigger) (DraftCheckpoint, error) {
	discovery := time.Now().Add(30 * time.Second)
	for {
		runs, resp, err := d.client.API().Actions.ListWorkflowRunsByFileName(ctx, repo.Owner, repo.Name, trigger.Workflow,
			&github.ListWorkflowRunsOptions{HeadSHA: trigger.HeadSHA, Event: trigger.actionsEvent()})
		if err == nil {
			discovery = time.Time{}
			checkpoint, checkErr := d.pollDraftUpload(ctx, repo, trigger, runs.WorkflowRuns)
			if checkErr != nil || checkpoint.Draft != 0 {
				return checkpoint, checkErr
			}
		} else if !workflowIndexPending(resp, discovery) {
			return DraftCheckpoint{}, err
		}
		select {
		case <-ctx.Done():
			return DraftCheckpoint{}, fmt.Errorf("wait for draft upload: %w", ctx.Err())
		case <-time.After(4 * time.Second):
		}
	}
}

func (d *GitHubDriver) pollDraftUpload(ctx context.Context, repo Repo, trigger Trigger, runs []*github.WorkflowRun) (DraftCheckpoint, error) {
	api := d.client.API()
	if len(runs) == 0 {
		return DraftCheckpoint{}, nil
	}
	result, err := completedGitHubRun(runs, repo.ID, trigger)
	if err != nil || result.ID != "" {
		return DraftCheckpoint{}, fmt.Errorf("unexpected or already finished draft workflow %s: %w", result.WebURL, ErrVerification)
	}
	releases, _, err := api.Repositories.ListReleases(ctx, repo.Owner, repo.Name, nil)
	if err != nil || len(releases) == 0 {
		return DraftCheckpoint{}, err
	}
	if draftUploadPending(releases[0]) {
		return DraftCheckpoint{}, nil
	}
	run := runs[0]
	if len(releases) != 1 || !draftCheckpoint(run, releases[0], repo.ID, trigger.Tag) {
		return DraftCheckpoint{}, fmt.Errorf("unexpected draft checkpoint: %w", ErrVerification)
	}
	tag, err := d.GitHubReleaseTag(ctx, repo, trigger.Tag, trigger.HeadSHA)
	if err != nil {
		return DraftCheckpoint{}, err
	}

	return DraftCheckpoint{Run: run.GetID(), Draft: releases[0].GetID(), Asset: releases[0].Assets[0].GetID(), Tag: trigger.Tag, TagObject: tag}, nil
}

func draftUploadPending(draft *github.RepositoryRelease) bool {
	return len(draft.Assets) == 0 || draft.Assets[0].GetState() == "starter"
}

func draftCheckpoint(run *github.WorkflowRun, draft *github.RepositoryRelease, repoID int64, tag string) bool {
	if run.GetRepository().GetID() != repoID || run.GetHeadBranch() != tag || run.GetStatus() != "in_progress" {
		return false
	}

	return validDraft(draft, run.GetID(), tag)
}

func validDraft(draft *github.RepositoryRelease, run int64, tag string) bool {
	return draft.GetID() > 0 && draft.GetDraft() && !draft.GetPrerelease() && draft.PublishedAt == nil &&
		draft.GetTagName() == tag && draft.GetName() == fmt.Sprintf("checkpoint-%d-1", run) &&
		len(draft.Assets) == 1 && uploadedDraftPayload(draft.Assets[0])
}

func uploadedDraftPayload(asset *github.ReleaseAsset) bool {
	return asset.GetID() > 0 && asset.GetName() == "payload.txt" && asset.GetState() == githubUploaded
}
