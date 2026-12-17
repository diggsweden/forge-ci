// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

const gitlabReadRegistry = "read_registry"

type registryGrant struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Username  string   `json:"username"`
	Token     string   `json:"token"`
	Scopes    []string `json:"scopes"`
	ExpiresAt string   `json:"expires_at"`
	Expired   bool     `json:"expired"`
	Revoked   bool     `json:"revoked"`
}

func (g registryGrant) hasExactScopes(publish bool) bool {
	if publish {
		return len(g.Scopes) == 2 && slices.Contains(g.Scopes, gitlabReadRegistry) && slices.Contains(g.Scopes, "write_registry")
	}

	return slices.Equal(g.Scopes, []string{gitlabReadRegistry})
}

func (g registryGrant) valid(expiry string, publish bool) bool {
	return g.hasExactScopes(publish) && !g.Expired && !g.Revoked &&
		g.Username != "" && g.Token != "" && strings.TrimSpace(g.Token) == g.Token &&
		(g.ExpiresAt == expiry || g.ExpiresAt == expiry+"T00:00:00.000Z")
}

func (d *GitLabDriver) registryProject(ctx context.Context, t *testing.T, repo Repo, private bool) string {
	t.Helper()
	project, registry := d.grantProject(ctx, t, repo, private)
	reg := d.endpoint.OCIRegistry
	if reg == nil || "https://"+registry != strings.TrimSuffix(reg.BaseURL, "/")+"/"+repo.Owner+"/"+repo.Name {
		t.Fatal("GitLab scratch project or registry mismatch")
	}

	return project
}

// ProjectPublisher creates a registry-only deploy token for one private
// scratch project. Revoke it before project cleanup, even if login fails.
func (d *GitLabDriver) ProjectPublisher(ctx context.Context, t *testing.T, repo Repo) (string, []byte) {
	t.Helper()
	project := d.registryProject(ctx, t, repo, true)
	grant := d.registryToken(ctx, t, project, repo.Name, true)

	return grant.Username, []byte(grant.Token)
}

func pinnedPublication(consumer, publication Repo) bool {
	return consumer.ID > 0 && publication.ID > 0 && publication.ID != consumer.ID &&
		publication.ID == consumer.PublicationID && publication.Owner+"/"+publication.Name == consumer.PublicationProject
}

func (d *GitLabDriver) publicationProjects(ctx context.Context, t *testing.T, consumer, publication Repo) (string, string) {
	t.Helper()
	if !pinnedPublication(consumer, publication) {
		t.Fatal("wrong release publication project")
	}

	return d.registryProject(ctx, t, consumer, true), d.registryProject(ctx, t, publication, true)
}

// ProvisionImageRelease limits the Developer API grant to the private
// publication project. Preflight reads its API and cleanup deletes candidate
// tags through it. Never return the writer for controller readback.
func (d *GitLabDriver) ProvisionImageRelease(ctx context.Context, t *testing.T, consumer, publication Repo) {
	t.Helper()
	project, target := d.publicationProjects(ctx, t, consumer, publication)
	writer := d.projectAccessToken(ctx, t, target, publication.Name, 30)
	for _, variable := range []projectVariable{
		{Key: "RELEASE_REGISTRY_USER", Value: "oauth2", Scope: "release/registry/*"},
		{Key: "RELEASE_REGISTRY_TOKEN", Value: writer.Token, Scope: "release/registry/*", Masked: true},
	} {
		if err := d.setProtectedVariable(ctx, project, variable); err != nil {
			t.Fatal(err)
		}
	}
}

// ProjectReader limits candidate observation to one private scratch registry.
func (d *GitLabDriver) ProjectReader(ctx context.Context, t *testing.T, repo Repo) (string, []byte) {
	t.Helper()
	project := d.registryProject(ctx, t, repo, true)

	return d.registryReader(ctx, t, project, repo.Name)
}

// PublicationReader issues a controller-only, pull-only deploy token.
func (d *GitLabDriver) PublicationReader(ctx context.Context, t *testing.T, consumer, publication Repo) (string, []byte) {
	t.Helper()
	_, target := d.publicationProjects(ctx, t, consumer, publication)

	return d.registryReader(ctx, t, target, publication.Name)
}

func (d *GitLabDriver) registryReader(ctx context.Context, t *testing.T, project, name string) (string, []byte) {
	t.Helper()
	reader := d.registryToken(ctx, t, project, name+"-reader", false)

	return reader.Username, []byte(reader.Token)
}

// ProvisionParentReader is restricted to the private consumer's separately
// pinned publication project. Only parent-fetch jobs receive this grant.
func (d *GitLabDriver) ProvisionParentReader(ctx context.Context, t *testing.T, consumer, publication Repo) (string, []byte) {
	t.Helper()
	project, parent := d.publicationProjects(ctx, t, consumer, publication)
	grant := d.registryToken(ctx, t, parent, publication.Name+"-parent", false)
	for _, variable := range []projectVariable{
		{Key: "PARENT_REGISTRY_USER", Value: grant.Username},
		{Key: "PARENT_REGISTRY_READ_TOKEN", Value: grant.Token, Masked: true},
		{Key: "PARENT_REGISTRY_AUTH_ORIGIN", Value: strings.TrimSuffix(d.endpoint.WebBaseURL, "/")},
	} {
		variable.Scope = "release/parent-pull"
		if err := d.setProtectedVariable(ctx, project, variable); err != nil {
			t.Fatal(err)
		}
	}

	return grant.Username, []byte(grant.Token)
}

func (d *GitLabDriver) registryToken(ctx context.Context, t *testing.T, project, name string, publish bool) registryGrant {
	t.Helper()
	endpoint := project + "/deploy_tokens"
	scopes := []string{gitlabReadRegistry}
	if publish {
		scopes = append(scopes, "write_registry")
	}
	expiry := time.Now().UTC().Add(25 * time.Hour).Format(time.DateOnly)
	var grant registryGrant
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, endpoint, map[string]any{
		fieldName: name, "expires_at": expiry, "scopes": scopes,
	}, &grant); err != nil {
		t.Fatal("GitLab deploy token creation not acknowledged; do not retry")
	}
	if grant.ID <= 0 || grant.Name != name {
		t.Fatal("unidentified GitLab deploy token")
	}
	d.revokeProjectGrant(ctx, t, endpoint, grant.ID)
	if !grant.valid(expiry, publish) {
		t.Fatal("unexpected GitLab registry credentials, scope or expiry")
	}

	return grant
}

func (d *GitLabDriver) revokeProjectGrant(ctx context.Context, t *testing.T, endpoint string, id int64) {
	t.Helper()
	revoke := fmt.Sprintf("%s/%d", endpoint, id)
	t.Cleanup(func() {
		clean, cancel := lanetime.CleanupContext(ctx, time.Minute)
		defer cancel()
		if err := labSendJSON(clean, d.client, http.MethodDelete, revoke, nil); err != nil {
			t.Errorf("revoke GitLab project grant: %v", err)

			return
		}
		if strings.HasSuffix(endpoint, "/deploy_tokens") {
			var current registryGrant
			err := d.releaseJSON(clean, revoke, &current)
			if !errors.Is(err, errNotFound) && (err != nil || current.ID != id || !current.Revoked) {
				t.Errorf("GitLab deploy token %d revocation unconfirmed", id)
			}
		}
	})
}
