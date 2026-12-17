// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const selfScope = `mutation($project: ID!) {
  ciJobTokenScopeUpdatePolicies(input: {
    projectPath: $project, targetPath: $project, defaultPermissions: false,
    jobTokenPolicies: [READ_JOBS, READ_PACKAGES, READ_PIPELINES, READ_RELEASES, READ_REPOSITORIES]
  }) { errors }
}`

// RestrictJobToken narrows the disposable consumer's token on its own
// project. The job still has to demonstrate a working authenticated read.
func (d *GitLabDriver) RestrictJobToken(ctx context.Context, repo Repo) error {
	if repo.ID <= 0 || !strings.HasPrefix(repo.Name, DefaultNamespace) {
		return ErrVerification
	}
	var scope struct {
		Enabled bool `json:"inbound_enabled"`
	}
	url := fmt.Sprintf("%s/projects/%d/job_token_scope", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	if err := labGetJSON(ctx, d.client, url, &scope); err != nil {
		return err
	}
	if !scope.Enabled {
		return fmt.Errorf("inbound job-token allowlist disabled: %w", ErrVerification)
	}
	var result struct {
		Errors []any `json:"errors"`
		Data   struct {
			Update *struct {
				Errors []string `json:"errors"`
			} `json:"ciJobTokenScopeUpdatePolicies"`
		} `json:"data"`
	}
	request := map[string]any{"query": selfScope, "variables": map[string]string{"project": repo.Owner + "/" + repo.Name}}
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, strings.TrimRight(d.endpoint.WebBaseURL, "/")+"/api/graphql", request, &result); err != nil {
		return err
	}
	if len(result.Errors) > 0 || result.Data.Update == nil || result.Data.Update.Errors == nil || len(result.Data.Update.Errors) > 0 {
		return fmt.Errorf("job token self-scope refused: %w", ErrVerification)
	}

	return nil
}

// SeedPolicyRelease creates an independent control before the build runs.
func (d *GitLabDriver) SeedPolicyRelease(ctx context.Context, repo Repo, sha string) error {
	url := fmt.Sprintf("%s/projects/%d/releases", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)

	return labSendJSON(ctx, d.client, http.MethodPost, url, map[string]string{"tag_name": "v0.0.0-sentinel", gitlabFieldRef: sha, fieldName: "sentinel", "description": sentinelDescription})
}

const sentinelDescription = "original"

// VerifyPolicyWrites checks the actual project after the in-job denial probes.
func (d *GitLabDriver) VerifyPolicyWrites(ctx context.Context, repo Repo) error {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	var releases []struct {
		Tag         string `json:"tag_name"`
		Description string `json:"description"`
	}
	if err := labGetJSON(ctx, d.client, project+"/releases", &releases); err != nil {
		return err
	}
	if len(releases) != 1 || releases[0].Tag != "v0.0.0-sentinel" || releases[0].Description != sentinelDescription {
		return fmt.Errorf("release control changed: %w", ErrVerification)
	}

	return d.verifyEmptyProjectPackages(ctx, project)
}

func (d *GitLabDriver) verifyEmptyProjectPackages(ctx context.Context, project string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, project+"/packages", http.NoBody)
	if err != nil {
		return err
	}
	d.client.Authorize(req)
	resp, err := d.client.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("project packages HTTP %d: %w", resp.StatusCode, ErrHTTPStatus)
	}
	if packageHeadersIndicateResults(resp.Header) {
		return fmt.Errorf("incomplete project package inventory: %w", ErrVerification)
	}
	const limit = 4096
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	var packages []registryPackage
	if len(body) > limit || json.Unmarshal(body, &packages) != nil || packages == nil || len(packages) != 0 {
		return fmt.Errorf("expected empty project package inventory: %w", ErrVerification)
	}

	return nil
}

// Any continuation contradicts an empty first page.
func packageHeadersIndicateResults(header http.Header) bool {
	total := header.Get("X-Total")

	return header.Get("X-Next-Page") != "" || total != "" && total != "0" ||
		strings.Contains(strings.Join(header.Values("Link"), ","), `rel="next"`)
}
