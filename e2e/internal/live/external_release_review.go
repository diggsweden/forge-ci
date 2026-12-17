// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// ReleaseReview stages a sibling of the release commit, not a rewrite of
// released main. Only the dedicated, committed MR gate opts a release in.
func (c ExternalConsumer) ReleaseReview(t *testing.T, layer PublishedLayer, image, lintImage string) ExternalConsumer {
	t.Helper()
	c.bindComponents(t, layer, image, lintImage, true)
	if c.Policy != "" {
		c.git(t, "read-tree", c.Main)
		c.Head = c.markerCommit(t)
	}

	return c
}

// ConfirmConsumerPolicy also rechecks the disabled push and pipeline overrides
// after the independent provisioner has finished.
func (d *GitLabDriver) ConfirmConsumerPolicy(ctx context.Context, repo, policy Repo, sha string) error {
	if repo.ID <= 0 || policy.ID <= 0 || repo.ID == policy.ID || !matchesFormat(sha, formatSHA1) {
		return ErrVerification
	}

	return confirmPolicy(ctx, d.client, d.projectURL(repo), "policy.yml@"+policy.Owner+"/"+policy.Name+":"+sha)
}

// Request metadata only. The project variables REST list also returns values.
const releaseVariableMetadata = `query($path: ID!) {
  project(fullPath: $path) {
    fullPath
    ciVariables(first: 100) {
      pageInfo { hasNextPage }
      nodes { key protected environmentScope }
    }
  }
}`

func (d *GitLabDriver) verifyReleaseScopes(ctx context.Context, repo Repo) error {
	var response struct {
		Errors []any `json:"errors"`
		Data   struct {
			Project struct {
				Path      string `json:"fullPath"`
				Variables struct {
					Page struct {
						More *bool `json:"hasNextPage"`
					} `json:"pageInfo"`
					Nodes []struct {
						Key       string `json:"key"`
						Protected bool   `json:"protected"`
						Scope     string `json:"environmentScope"`
					} `json:"nodes"`
				} `json:"ciVariables"`
			} `json:"project"`
		} `json:"data"`
	}
	query := struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}{releaseVariableMetadata, map[string]string{"path": repo.Owner + "/" + repo.Name}}
	url := strings.TrimRight(d.endpoint.WebBaseURL, "/") + "/api/graphql"
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, url, query, &response); err != nil {
		return err
	}
	vars := response.Data.Project.Variables
	if len(response.Errors) != 0 || response.Data.Project.Path != repo.Owner+"/"+repo.Name || vars.Page.More == nil || *vars.Page.More || vars.Nodes == nil {
		return fmt.Errorf("incomplete GitLab release variable scope metadata: %w", ErrVerification)
	}
	for _, v := range vars.Nodes {
		if !isolatedReleaseVariable(v.Key, v.Scope, v.Protected) {
			return fmt.Errorf("external provisioner left variables outside protected release scopes: %w", ErrVerification)
		}
	}

	return nil
}

func isolatedReleaseVariable(key, scope string, protected bool) bool {
	const publicKey = "COSIGN_PUBLIC_KEY"

	return protected && key != "" && (key == publicKey || strings.HasPrefix(scope, "release/"))
}

// OpenReleasedConsumerMR pushes only the trial branch, after checking the
// release grant boundary and before any Reporter grant exists.
func (d *GitLabDriver) OpenReleasedConsumerMR(ctx context.Context, repo Repo, consumer ExternalConsumer, final string) (int64, error) {
	if _, err := d.repositoryHandle(repo); err != nil {
		return 0, err
	}
	if consumer.Policy == "" || !matchesFormat(consumer.Head, repo.ObjectFormat) || !matchesFormat(final, repo.ObjectFormat) || final == consumer.Main {
		return 0, ErrVerification
	}
	if err := d.verifyReleaseScopes(ctx, repo); err != nil {
		return 0, err
	}
	project := d.projectURL(repo)
	if err := d.requireConsumerPipeline(ctx, project); err != nil {
		return 0, err
	}
	pr := pushedPR{base: defaultBranch, baseSHA: final, head: consumer.Trigger().Branch, headSHA: consumer.Head}
	if err := d.waitForHeads(ctx, project+"/repository/branches", map[string]string{pr.base: final}); err != nil {
		return 0, err
	}
	if err := pr.pushConsumerHead(ctx, d.git, consumer.dir, repo.CloneURL, d.endpoint.Forge); err != nil {
		return 0, err
	}

	return d.waitConsumerMR(ctx, project, pr)
}

// VerifyReleasedBranches checks both revisions without requiring an empty
// release inventory, which was checked independently before opening the MR.
func (d *GitLabDriver) VerifyReleasedBranches(ctx context.Context, repo Repo, consumer ExternalConsumer, final string) error {
	return d.waitForHeads(ctx, d.projectURL(repo)+"/repository/branches", map[string]string{
		defaultBranch: final, consumer.Trigger().Branch: consumer.Head,
	})
}
