// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/google/go-github/v91/github"
)

// PushGitHubMetaReview seeds only empty parents with Actions off. The rendered
// caller arrives separately, after the original Actions policy is verified.
func (d *GitHubDriver) PushGitHubMetaReview(ctx context.Context, repo Repo, dir string, trigger Trigger) (string, error) {
	if trigger.Kind != TriggerPR || trigger.BaseBranch != defaultBranch || trigger.Branch != "development" {
		return "", ErrMissingInput
	}
	source, err := githubMetaSource(ctx, dir, trigger.Overlays)
	if err != nil {
		return "", err
	}
	seed := githubSelfBuild{api: d.client.API(), repo: repo, git: d.git, metaHistory: true}
	if err = seed.push(ctx, source, nil); err != nil {
		return "", err
	}
	if err = d.waitMetaWorkflows(ctx, repo, source.SHA, trigger.Workflow); err != nil {
		return "", err
	}
	if err = d.git(ctx, dir, "remote", "add", "origin", repo.CloneURL); err != nil {
		return "", err
	}
	if err = pushPRTrigger(ctx, dir, trigger.HeadChanges, trigger.Branch, d.git); err != nil {
		return "", err
	}
	head, err := resolveGitHEAD(ctx, dir, formatSHA1)
	if err != nil {
		return "", err
	}
	_, _, err = d.client.API().PullRequests.Create(ctx, repo.Owner, repo.Name, github.CreatePullRequest{
		Title: new("e2e pull request"), Head: trigger.Branch, Base: trigger.BaseBranch,
	})

	return head, err
}

func (d *GitHubDriver) waitMetaWorkflows(ctx context.Context, repo Repo, sha, review string) error {
	for _, workflow := range []string{review, "snapshot.yml", "release-workflow.yml"} {
		if err := d.waitSelfBuildWorkflow(ctx, repo, Trigger{HeadSHA: sha, Workflow: workflow}); err != nil {
			return err
		}
	}

	return d.checkGitHubMain(ctx, repo, false, sha)
}

func githubMetaSource(ctx context.Context, dir string, files map[string]string) (SelfBuildSource, error) {
	if err := runLocalGit(ctx, dir, "init", "-b", defaultBranch, "--object-format=sha1"); err != nil {
		return SelfBuildSource{}, err
	}
	// A single import avoids starting 600 Git processes. No consumer file
	// enters the index until the entire empty first-parent chain exists.
	const email = "forge-ci-e2e@example.invalid"
	const author = "forge-ci-e2e <" + email + ">"
	var stream strings.Builder
	for i := 1; i <= 600; i++ {
		message := fmt.Sprintf("chore: seed the history, commit %d of 600\n\nSigned-off-by: %s\n", i, author)
		fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter %s %d +0000\ndata %d\n%s\n", author, 1700000000+i, len(message), message)
	}
	cmd := exec.CommandContext(ctx, "git", "fast-import", "--quiet")
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(stream.String())
	if err := cmd.Run(); err != nil {
		return SelfBuildSource{}, fmt.Errorf("import meta history: %w", err)
	}
	if err := applyOverlays(dir, files); err != nil {
		return SelfBuildSource{}, err
	}
	const gitConfig, gitCommit = "config", "commit"
	for _, args := range [][]string{
		{gitConfig, "user.name", "forge-ci-e2e"},
		{gitConfig, "user.email", email},
		{"add", "-A"},
		{gitCommit, "-m", "feat: publish fileless meta release"},
	} {
		if err := runLocalGit(ctx, dir, args...); err != nil {
			return SelfBuildSource{}, err
		}
	}

	return FreezeSelfBuild(ctx, dir)
}
