// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func (d *GitLabDriver) grantProject(ctx context.Context, t *testing.T, repo Repo, private bool) (string, string) {
	t.Helper()
	if _, err := d.repositoryHandle(repo); err != nil {
		t.Fatal(err)
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	var current struct {
		formatMetadata
		Registry string `json:"container_registry_image_prefix"`
	}
	if err := labGetJSON(ctx, d.client, project, &current); err != nil {
		t.Fatal(err)
	}
	visibility := gitlabPublic
	if private {
		visibility = visibilityPrivate
	}
	if current.ID != repo.ID || current.Path != repo.Owner+"/"+repo.Name || current.Visibility != visibility ||
		repo.Owner != d.endpoint.Owner() || !strings.HasPrefix(repo.Name, d.session.RunPrefix()) {
		t.Fatal("expected current scratch project with requested visibility")
	}

	return project, current.Registry
}

// ProvisionRuntimeSigning is only for a new private runtime mirror. GitLab's
// native job token publishes; the controller receives only registry reads.
func (d *GitLabDriver) ProvisionRuntimeSigning(ctx context.Context, t *testing.T, repo Repo, public, encrypted, password string) (string, []byte) {
	t.Helper()
	project := d.registryProject(ctx, t, repo, true)
	var current struct {
		Empty bool   `json:"empty_repo"`
		CI    string `json:"ci_config_path"`
	}
	if err := labGetJSON(ctx, d.client, project, &current); err != nil || !current.Empty || current.CI != "" && current.CI != ".gitlab-ci.yml" {
		t.Fatal("expected an empty runtime project with the default pipeline")
	}
	if err := d.snapshotProtection(ctx, project); err != nil {
		t.Fatal(err)
	}
	// The promotion job restores the final newline with printf.
	for _, variable := range []projectVariable{
		{Key: "COSIGN_PUBLIC_KEY", Value: strings.TrimSuffix(public, "\n"), Scope: "*"},
		{Key: "COSIGN_KEY", Value: encrypted, Scope: "runtime-sign"},
		{Key: "COSIGN_PASSWORD", Value: password, Scope: "runtime-sign", Masked: true},
	} {
		if err := d.setProtectedVariable(ctx, project, variable); err != nil {
			t.Fatal(err)
		}
	}
	reader := d.registryToken(ctx, t, project, repo.Name+"-reader", false)

	return reader.Username, []byte(reader.Token)
}

// ProvisionFileRelease binds the release grant to the selected scratch
// consumer after its separate policy has been pinned.
func (d *GitLabDriver) ProvisionFileRelease(ctx context.Context, t *testing.T, repo Repo, private bool, bot *SSHSigner, public, encryptedKey, passphrase string) {
	t.Helper()
	project, _ := d.grantProject(ctx, t, repo, private)
	if _, err := d.installReleaseKey(ctx, project, bot.PublicKeyLine); err != nil {
		t.Fatal(err)
	}
	token := d.projectAccessToken(ctx, t, project, repo.Name, 40).Token
	for _, variable := range []projectVariable{
		{Key: "COSIGN_PUBLIC_KEY", Value: public, Scope: "*"},
		{Key: releaseSSHSigningKey, Value: bot.PrivateKeyPEM, Scope: "release/prepare"},
		{Key: "RELEASE_COSIGN_PRIVATE_KEY", Value: encryptedKey, Scope: "release/registry/signing"},
		{Key: "RELEASE_COSIGN_PASSPHRASE", Value: passphrase, Scope: "release/registry/signing", Masked: true},
		{Key: "RELEASE_TOKEN", Value: token, Scope: "release/publish", Masked: true},
	} {
		if err := d.setProtectedVariable(ctx, project, variable); err != nil {
			t.Fatal(err)
		}
	}
}

const releaseAPIScope = "api"

type releaseGrant struct {
	UserID  int64    `json:"user_id"`
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Level   int      `json:"access_level"`
	Scopes  []string `json:"scopes"`
	Expires string   `json:"expires_at"`
	Token   string   `json:"token"`
}

func (g releaseGrant) valid(expiry string, level int) bool {
	return (level == 40 || level == 30 || level == 20) && g.Level == level && slices.Equal(g.Scopes, []string{releaseAPIScope}) && g.Expires == expiry && g.Token != ""
}

func (d *GitLabDriver) projectAccessToken(ctx context.Context, t *testing.T, project, name string, level int) releaseGrant {
	t.Helper()
	endpoint := project + "/access_tokens"
	expiry := time.Now().UTC().Add(25 * time.Hour).Format(time.DateOnly)
	var grant releaseGrant
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, endpoint, map[string]any{
		fieldName: name, "access_level": level, "scopes": []string{releaseAPIScope}, "expires_at": expiry,
	}, &grant); err != nil {
		t.Fatal("GitLab project token creation not acknowledged; do not retry")
	}
	if grant.ID <= 0 || grant.Name != name {
		t.Fatal("unidentified project grant")
	}
	d.revokeProjectGrant(ctx, t, endpoint, grant.ID)
	if !grant.valid(expiry, level) {
		t.Fatal("unexpected project grant")
	}

	return grant
}
