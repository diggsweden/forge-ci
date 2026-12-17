// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type branchPolicy struct {
	Name  string `json:"name"`
	Force *bool  `json:"allow_force_push"`
	Push  []struct {
		ID    int64 `json:"id"`
		Key   int64 `json:"deploy_key_id"`
		User  int64 `json:"user_id"`
		Group int64 `json:"group_id"`
	} `json:"push_access_levels"`
}

func (b branchPolicy) restricted(key int64) bool {
	if key <= 0 || b.Name != defaultBranch || b.Force == nil || *b.Force || len(b.Push) != 1 {
		return false
	}
	entry := b.Push[0]

	return entry.Key == key && entry.User == 0 && entry.Group == 0
}

// CheckBranchProtection checks the initial API commit or, with a consumer
// directory, a Git push of the consumer tree into the empty project.
func (d *GitLabDriver) CheckBranchProtection(ctx context.Context, repo Repo, publicKey, consumerDir string) error {
	if repo.ID <= 0 || !strings.HasPrefix(repo.Name, DefaultNamespace) {
		return ErrVerification
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	id, err := d.installReleaseKey(ctx, project, publicKey)
	if err != nil {
		return err
	}
	if consumerDir == "" {
		commit := initialGitLabCommit("test: seed protected branch", "README.md", "release control\n")
		if err := labSendJSON(ctx, d.client, http.MethodPost, project+"/repository/commits", commit); err != nil {
			return err
		}
	} else if err := d.pushProtectedConsumer(ctx, repo, consumerDir, project); err != nil {
		return err
	}

	return d.verifyMain(ctx, project, id)
}

func (d *GitLabDriver) installReleaseKey(ctx context.Context, project, publicKey string) (int64, error) {
	var key struct {
		ID int64 `json:"id"`
	}
	deploy := struct {
		Title   string `json:"title"`
		Key     string `json:"key"`
		CanPush bool   `json:"can_push"`
	}{"fixture release signer", publicKey, true}
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, project+"/deploy_keys", deploy, &key); err != nil {
		return 0, err
	}
	if key.ID <= 0 {
		return 0, ErrVerification
	}

	return key.ID, d.protectMain(ctx, project, key.ID)
}

func (d *GitLabDriver) pushProtectedConsumer(ctx context.Context, repo Repo, dir, project string) error {
	head, err := d.PushTree(ctx, repo, dir, Trigger{Kind: TriggerPush, BaseBranch: defaultBranch})
	if err != nil {
		return err
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, map[string]string{defaultBranch: head}); err != nil {
		return err
	}
	var current struct {
		Branch string `json:"default_branch"`
	}
	if err = labGetJSON(ctx, d.client, project, &current); err != nil {
		return err
	}
	if current.Branch != defaultBranch {
		return fmt.Errorf("consumer default branch %q: %w", current.Branch, ErrVerification)
	}

	return nil
}

func initialGitLabCommit(message, path, content string) map[string]any {
	return map[string]any{"branch": defaultBranch, "commit_message": message, "actions": []map[string]string{
		{"action": "create", "file_path": path, "content": content},
	}}
}

func (d *GitLabDriver) protectMain(ctx context.Context, project string, key int64) error {
	endpoint := project + "/protected_branches"
	var current branchPolicy
	err := labGetJSON(ctx, d.client, endpoint+"/main", &current)
	method := http.MethodPost
	update := map[string]any{"allow_force_push": false}
	permissions := []map[string]any{{"deploy_key_id": key}}
	switch {
	case errors.Is(err, errNotFound):
		update["name"] = defaultBranch
	case err != nil:
		return err
	default:
		if current.Name != defaultBranch {
			return ErrVerification
		}
		method = http.MethodPatch
		endpoint += "/main"
		for _, entry := range current.Push {
			if entry.ID <= 0 {
				return ErrVerification
			}
			permissions = append(permissions, map[string]any{"id": entry.ID, "_destroy": true})
		}
	}
	update["allowed_to_push"] = permissions
	if err = labSendJSON(ctx, d.client, method, endpoint, update); err != nil {
		return err
	}

	return d.verifyMain(ctx, project, key)
}

func (d *GitLabDriver) verifyMain(ctx context.Context, project string, key int64) error {
	var policy branchPolicy
	if err := labGetJSON(ctx, d.client, project+"/protected_branches/main", &policy); err != nil {
		return err
	}
	if !policy.restricted(key) {
		return fmt.Errorf("main is not restricted to deploy key %d: %w", key, ErrVerification)
	}

	return nil
}
