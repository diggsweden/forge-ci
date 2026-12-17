// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
)

// BranchHead resolves a branch's current commit SHA via the GitLab REST API.
// The expected source server must match the runner's GitLab server so a source
// guard cannot query another host or forward credentials there.
func (p *Provider) BranchHead(ctx context.Context, serverURL, repository, branch string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	apiBase, headers := p.apiContext()
	server := strings.TrimRight(strings.TrimSpace(apiBase), "/")

	if strings.TrimRight(strings.TrimSpace(serverURL), "/") != server || !domaingit.ValidRefName("refs/heads/"+branch) {
		return "", fmt.Errorf("branch source must name this forge and a valid branch: %w", errs.ErrValidation)
	}

	if _, err := p.ParseRepository(repository); err != nil {
		return "", err
	}

	// GitLab permits CI_JOB_TOKEN on the commit endpoint, but not the
	// single-branch endpoint. Resolve the fully qualified ref to avoid a
	// same-named tag and the branch list's cached view before promotion.
	endpoint := projectEndpoint(apiBase, repository) + "/repository/commits/" + url.PathEscape("refs/heads/"+branch) + "?stats=false"

	body, err := getJSON(ctx, p.HTTPClient, endpoint, headers)
	if err != nil {
		return "", fmt.Errorf("gitlab branch head: %w", err)
	}

	var result struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("gitlab decode branch head: %w", err)
	}

	if !domaingit.ValidCommitSHA(result.ID) {
		return "", fmt.Errorf("gitlab branch head is missing a full commit identity: %w", errs.ErrMalformedInput)
	}

	return result.ID, nil
}
