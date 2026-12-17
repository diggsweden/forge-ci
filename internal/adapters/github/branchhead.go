// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
)

// BranchHead resolves a branch's current commit SHA via the GitHub REST API.
// The expected source server must match the runner's GitHub server so a source
// guard cannot query another host or forward credentials there.
func (p *Provider) BranchHead(ctx context.Context, serverURL, repository, branch string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	server := p.serverURL()
	if server == "" {
		return "", fmt.Errorf("github branch head requires GITHUB_SERVER_URL: %w", errs.ErrInvalidConfig)
	}

	if strings.TrimRight(strings.TrimSpace(serverURL), "/") != server || !domaingit.ValidRefName("refs/heads/"+branch) {
		return "", fmt.Errorf("branch source must name this forge and a valid branch: %w", errs.ErrValidation)
	}

	owner, name, err := splitRepo(repository)
	if err != nil {
		return "", err
	}

	endpoint := p.restURL("/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/branches/" + url.PathEscape(branch))

	body, err := getJSON(ctx, p.HTTPClient, endpoint, apiHeaders(p.apiToken()))
	if err != nil {
		return "", fmt.Errorf("github branch head: %w", err)
	}

	var result struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("github decode branch head: %w", err)
	}

	if !domaingit.ValidCommitSHA(result.Commit.SHA) {
		return "", fmt.Errorf("github branch head is missing a full commit identity: %w", errs.ErrMalformedInput)
	}

	return result.Commit.SHA, nil
}
