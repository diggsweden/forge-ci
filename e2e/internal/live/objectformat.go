// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

const (
	visibilityPrivate = "private"
	formatSHA1        = "sha1"
	formatSHA256      = "sha256"
)

func matchesFormat(sha, format string) bool {
	_, err := hex.DecodeString(sha)

	return err == nil && (format == formatSHA1 && len(sha) == 40 || format == formatSHA256 && len(sha) == 64)
}

type formatMetadata struct {
	ID         int64  `json:"id"`
	FullName   string `json:"full_name"`
	Path       string `json:"path_with_namespace"`
	Visibility string `json:"visibility"`
	Private    *bool  `json:"private"`
}

func supportedFormat(format string) bool { return format == formatSHA1 || format == formatSHA256 }

// CheckPipeline commits the component include through GitLab so the server
// creates the root commit in the selected object format.
func (d *GitLabDriver) CheckPipeline(ctx context.Context, repo Repo, workflow string) (RunResult, error) {
	if _, err := d.repositoryHandle(repo); err != nil {
		return RunResult{}, err
	}
	if !supportedFormat(repo.ObjectFormat) {
		return RunResult{}, ErrMissingInput
	}
	endpoint := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	var permissions struct {
		Push *bool `json:"ci_push_repository_for_job_token_allowed"`
	}
	if err := labGetJSON(ctx, d.client, endpoint, &permissions); err != nil {
		return RunResult{}, err
	}
	if permissions.Push == nil || *permissions.Push {
		return RunResult{}, fmt.Errorf("consumer job token push not disabled: %w", ErrVerification)
	}
	var commit struct {
		ID string `json:"id"`
	}
	body := initialGitLabCommit("test: exercise check component", ".gitlab-ci.yml", workflow)
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, endpoint+"/repository/commits", body, &commit); err != nil {
		return RunResult{}, err
	}
	if !matchesFormat(commit.ID, repo.ObjectFormat) {
		return RunResult{}, ErrVerification
	}
	result, err := d.WaitForRun(ctx, repo, Trigger{Kind: TriggerPush, BaseBranch: defaultBranch, HeadSHA: commit.ID})
	result.Repo = repo
	result.HeadSHA = commit.ID

	return result, err
}
