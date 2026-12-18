// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"time"

	"github.com/google/go-github/v91/github"
)

// PublishGitHub runs the frozen CLI in a local fixture directory, with no
// inherited provider, API endpoint or credential overrides.
func (d *GitHubDriver) PublishGitHub(ctx context.Context, repo Repo, private bool, binary, dir, refusal string, args ...string) error {
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", private); err != nil {
		return err
	}
	argv := []string{"release", "publish", "--provider", d.Name(), "--repository", repo.Owner + "/" + repo.Name}
	// #nosec G204 -- operator's local build and fixed test arguments.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, binary, slices.Concat(argv, args)...)
	cmd.Dir = dir
	cmd.Env = []string{githubNoColor, "GH_TOKEN=" + d.doc.Token}
	out, err := cmd.CombinedOutput()
	defer clear(out)
	if bytes.Contains(out, []byte(d.doc.Token)) {
		return fmt.Errorf("credential in release diagnostics: %w", ErrVerification)
	}
	if refusal == "" {
		return err
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte(refusal)) {
		return fmt.Errorf("expected release refusal %q: %w", refusal, ErrVerification)
	}

	return nil
}

// GitHubReleaseTag returns the annotated object, not just its peeled commit.
// The draft and prerelease fixtures publish from main and never advance it.
func (d *GitHubDriver) GitHubReleaseTag(ctx context.Context, repo Repo, tag, head string) (string, error) {
	api := d.client.API().Git
	main, _, err := api.GetRef(ctx, repo.Owner, repo.Name, "heads/main")
	if err != nil {
		return "", err
	}
	if main.GetObject().GetType() != "commit" || main.GetObject().GetSHA() != head {
		return "", fmt.Errorf("unexpected release branch head: %w", ErrVerification)
	}
	ref, _, err := api.GetRef(ctx, repo.Owner, repo.Name, "tags/"+tag)
	if err != nil {
		return "", err
	}
	if ref.GetObject().GetType() != "tag" || ref.GetObject().GetSHA() == "" {
		return "", fmt.Errorf("expected annotated release tag: %w", ErrVerification)
	}

	return ref.GetObject().GetSHA(), nil
}

// GitHubReleases includes drafts and checks the tag still resolves to the
// original commit even when publication was refused.
func (d *GitHubDriver) GitHubReleases(ctx context.Context, repo Repo, tag, head string) ([]*github.RepositoryRelease, error) {
	api := d.client.API().Repositories
	commit, _, err := api.GetCommit(ctx, repo.Owner, repo.Name, "refs/tags/"+tag, nil)
	if err != nil {
		return nil, err
	}
	if commit.GetSHA() != head {
		return nil, fmt.Errorf("release tag moved: %w", ErrVerification)
	}
	releases, _, err := api.ListReleases(ctx, repo.Owner, repo.Name, nil)

	return releases, err
}

// Always probe the exact API asset anonymously. A redirect already grants
// access, so never follow it when checking a draft or private release.
func (d *GitHubDriver) openGitHubAsset(ctx context.Context, repo Repo, id int64, restricted bool) (io.ReadCloser, error) {
	if id <= 0 {
		return nil, ErrVerification
	}
	anonymous, err := github.NewClient(github.WithHTTPClient(&http.Client{Timeout: time.Minute}))
	if err != nil {
		return nil, err
	}
	storage := &http.Client{Timeout: time.Minute}
	if !restricted {
		body, _, downloadErr := anonymous.Repositories.DownloadReleaseAsset(ctx, repo.Owner, repo.Name, id, storage)

		return body, downloadErr
	}
	body, location, err := anonymous.Repositories.DownloadReleaseAsset(ctx, repo.Owner, repo.Name, id, nil)
	if body != nil {
		_ = body.Close()

		return nil, ErrVerification
	}
	var denial *github.ErrorResponse
	if location != "" || !errors.As(err, &denial) || denial.Response == nil || denial.Response.StatusCode != http.StatusNotFound {
		return nil, ErrVerification
	}
	body, _, err = d.client.API().Repositories.DownloadReleaseAsset(ctx, repo.Owner, repo.Name, id, storage)

	return body, err
}

// GitHubAsset reads a small fixture by ID.
func (d *GitHubDriver) GitHubAsset(ctx context.Context, repo Repo, id int64, restricted bool) ([]byte, error) {
	body, err := d.openGitHubAsset(ctx, repo, id, restricted)
	if err != nil || body == nil {
		return nil, fmt.Errorf("download asset %d: %w", id, ErrVerification)
	}
	defer func() { _ = body.Close() }()

	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if len(data) > limit {
		return nil, ErrVerification
	}

	return data, err
}
