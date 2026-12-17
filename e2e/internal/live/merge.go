// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type pull struct {
	Number     int64
	State      string
	Merged     *bool
	Merge      string `json:"merge_commit_sha"`
	Head, Base struct{ Ref, SHA string }
}

func (p pull) openAt(pr Trigger) bool {
	return p.Number > 0 && p.State == "open" && p.Merged != nil && !*p.Merged &&
		p.Head.Ref == pr.Branch && p.Head.SHA == pr.HeadSHA && p.Base.Ref == pr.BaseBranch
}

func (p pull) mergedFrom(before pull) bool {
	return p.Number == before.Number && p.State == "closed" && p.Merged != nil && *p.Merged &&
		p.Head == before.Head && p.Base.Ref == before.Base.Ref && p.Merge != ""
}

// MergeReviewed merges once, conditional on the tested head. The caller
// independently checks the returned commit's parents and tree in Git.
func (d *ForgejoDriver) MergeReviewed(ctx context.Context, repo Repo, pr Trigger) (string, error) {
	base := fmt.Sprintf("%s/repos/%s/%s/pulls", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.Owner, repo.Name)
	var pulls []pull
	if err := labGetJSON(ctx, d.client, base+"?state=all", &pulls); err != nil {
		return "", err
	}
	if len(pulls) != 1 {
		return "", fmt.Errorf("expected one pull request: %w", ErrVerification)
	}
	before := pulls[0]
	if !before.openAt(pr) {
		return "", fmt.Errorf("unexpected pull request before merge: %w", ErrVerification)
	}
	url := fmt.Sprintf("%s/%d", base, before.Number)
	if err := labSendJSON(ctx, d.client, http.MethodPost, url+"/merge", map[string]any{
		"Do": "merge", "head_commit_id": pr.HeadSHA, "delete_branch_after_merge": false, "force_merge": false, "merge_when_checks_succeed": false,
	}); err != nil {
		return "", err
	}
	var after pull
	if err := labGetJSON(ctx, d.client, url, &after); err != nil {
		return "", err
	}
	if !after.mergedFrom(before) {
		return "", fmt.Errorf("unexpected merged pull request: %w", ErrVerification)
	}

	return after.Merge, nil
}

type mergeRequest struct {
	IID        int64
	State, SHA string
	Source     string `json:"source_branch"`
	Target     string `json:"target_branch"`
	Status     string `json:"detailed_merge_status"`
	Merge      string `json:"merge_commit_sha"`
}

func (m mergeRequest) matches(pr Trigger) bool {
	return m.IID > 0 && m.SHA == pr.HeadSHA && m.Source == pr.Branch && m.Target == pr.BaseBranch
}

func (m mergeRequest) openedAt(pr Trigger) bool {
	return m.State == "opened" && m.matches(pr)
}

func (m mergeRequest) mergedAt(iid int64, pr Trigger) bool {
	return m.IID == iid && m.matches(pr) && m.State == "merged" && m.Merge != ""
}

// MergeReviewed waits only for transient GitLab mergeability checks. An
// uncertain response to the merge itself must never trigger a second write.
func (d *GitLabDriver) MergeReviewed(ctx context.Context, repo Repo, pr Trigger) (string, error) {
	base := fmt.Sprintf("%s/projects/%d/merge_requests", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	var requests []mergeRequest
	if err := labGetJSON(ctx, d.client, base, &requests); err != nil {
		return "", err
	}
	if len(requests) != 1 || !requests[0].matches(pr) {
		return "", fmt.Errorf("expected one reviewed merge request: %w", ErrVerification)
	}
	url := fmt.Sprintf("%s/%d", base, requests[0].IID)
	if err := d.waitMergeable(ctx, url, pr); err != nil {
		return "", err
	}
	if err := labSendJSON(ctx, d.client, http.MethodPut, url+"/merge", map[string]any{
		"sha": pr.HeadSHA, "squash": false, "should_remove_source_branch": false,
	}); err != nil {
		return "", err
	}
	var after mergeRequest
	if err := labGetJSON(ctx, d.client, url, &after); err != nil {
		return "", err
	}
	if !after.mergedAt(requests[0].IID, pr) {
		return "", fmt.Errorf("unexpected merged request: %w", ErrVerification)
	}

	return after.Merge, nil
}

func (d *GitLabDriver) waitMergeable(ctx context.Context, url string, pr Trigger) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		var current mergeRequest
		if err := labGetJSON(ctx, d.client, url, &current); err != nil {
			return err
		}
		if !current.openedAt(pr) {
			return fmt.Errorf("merge request changed: %w", ErrVerification)
		}
		switch current.Status {
		case "mergeable":
			return nil
		case "checking", "unchecked", "preparing", "ci_still_running":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		default:
			return fmt.Errorf("merge refused (%s): %w", current.Status, ErrVerification)
		}
	}
}

// PushRequest signs the checked-out commit without recreating the fixture.
func (d *labDriver) PushRequest(ctx context.Context, dir, tag string, signer *SSHSigner) error {
	return pushTagTrigger(ctx, dir, tag, signer.PrivateKeyPEM, d.git)
}
