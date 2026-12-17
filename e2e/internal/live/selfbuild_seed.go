// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-github/v91/github"
)

const selfBuildBranch = "self-build"

type githubSelfBuild struct {
	api         *github.Client
	repo        Repo
	git         gitRunner
	metaHistory bool
}

func (s githubSelfBuild) branch() string {
	if s.metaHistory {
		return defaultBranch
	}

	return selfBuildBranch
}

// GitHub can miss workflow discovery after a large initial push. Advance
// through the first parents with Actions off, leaving the candidate for a
// separate push. Never defer re-enabling Actions: on partial failure only
// NewScratchRepo's ID-bound cleanup should touch the repository.
func (s githubSelfBuild) push(ctx context.Context, source SelfBuildSource, vars map[string]string) error {
	history, err := source.selfBuildHistory(ctx)
	if err != nil {
		return err
	}
	before, err := s.checkEmptyScratch(ctx)
	if err != nil {
		return err
	}
	for name, value := range vars {
		if err := setGitHubVariable(ctx, s.api.Actions, s.repo, name, value); err != nil {
			return err
		}
	}
	if err := s.switchActions(ctx, false, before); err != nil {
		return err
	}
	if err := s.seedParents(ctx, source.dir, history); err != nil {
		return err
	}
	if err := unchangedLayer(ctx, source.dir, source.SHA); err != nil {
		return err
	}
	if err := s.switchActions(ctx, true, before); err != nil {
		return err
	}
	if _, err := s.checkRepo(ctx); err != nil {
		return err
	}

	return source.push(ctx, s.git, s.repo, s.branch())
}

func (s githubSelfBuild) seedParents(ctx context.Context, dir string, history []string) error {
	for chunk := range slices.Chunk(history, 100) {
		if _, err := s.checkRepo(ctx); err != nil {
			return err
		}
		ref := chunk[len(chunk)-1] + ":refs/heads/" + s.branch()
		if err := s.git(ctx, dir, "push", "--no-follow-tags", s.repo.CloneURL, ref); err != nil {
			return fmt.Errorf("seed self-build history: %w", err)
		}
	}

	return s.setDefault(ctx, history[len(history)-1])
}

func (s SelfBuildSource) selfBuildHistory(ctx context.Context) ([]string, error) {
	if err := unchangedLayer(ctx, s.dir, s.SHA); err != nil {
		return nil, err
	}
	// #nosec G204 -- frozen local checkout.
	shallow, err := exec.CommandContext(ctx, "git", "-C", s.dir, "rev-parse", "--is-shallow-repository").Output()
	if err != nil || string(shallow) != "false\n" {
		return nil, fmt.Errorf("self-build requires full history: %w", ErrVerification)
	}
	// #nosec G204 -- use the verified candidate's first parent, never a moving HEAD.
	out, err := exec.CommandContext(ctx, "git", "-C", s.dir, "rev-list", "--first-parent", "--reverse", s.SHA+"^").Output()
	if err != nil {
		return nil, fmt.Errorf("list self-build ancestors: %w", err)
	}
	history := strings.Fields(string(out))
	if len(history) == 0 {
		return nil, ErrVerification
	}

	return history, nil
}

func (s githubSelfBuild) checkRepo(ctx context.Context) (*github.Repository, error) {
	repo := s.repo
	current, _, err := s.api.Repositories.GetByID(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	if !matchesGitHubRepo(current, repo, githubTrialOrgID, false) || current.GetVisibility() != "public" ||
		current.GetCloneURL() != repo.CloneURL {
		return nil, fmt.Errorf("unexpected self-build repository: %w", ErrVerification)
	}

	return current, nil
}

func (s githubSelfBuild) acknowledged() bool {
	repo := s.repo
	scratch, ok := repo.Handle.(*githubScratch)
	pattern := `^fci-self-build-[0-9a-f]{8}$`
	if s.metaHistory {
		pattern = `^fci-gh-lifecycle-[0-9a-f]{8}$`
	}

	return ok && scratch != nil && repo.ID > 0 && scratch.repoID == repo.ID && scratch.actions == s.api.Actions &&
		regexp.MustCompile(pattern).MatchString(repo.Name) &&
		repo.CloneURL == "https://github.com/"+repo.Owner+"/"+repo.Name+".git"
}

func (s githubSelfBuild) checkEmptyScratch(ctx context.Context) (*github.ActionsPermissionsRepository, error) {
	repo := s.repo
	if !s.acknowledged() {
		return nil, fmt.Errorf("expected self-build scratch handle: %w", ErrVerification)
	}
	if _, err := s.checkRepo(ctx); err != nil {
		return nil, err
	}
	_, _, err := s.api.Repositories.ListCommits(ctx, repo.Owner, repo.Name, nil)
	var empty *github.ErrorResponse
	if !errors.As(err, &empty) || empty.Response.StatusCode != http.StatusConflict || empty.Message != "Git Repository is empty." {
		return nil, fmt.Errorf("cannot confirm empty self-build repository: %w", ErrVerification)
	}
	before, _, err := s.api.Repositories.GetActionsPermissions(ctx, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}
	if !before.GetEnabled() {
		return nil, fmt.Errorf("self-build requires enabled Actions: %w", ErrVerification)
	}

	return before, nil
}

func (s githubSelfBuild) switchActions(ctx context.Context, enabled bool, before *github.ActionsPermissionsRepository) error {
	repo := s.repo
	if _, err := s.checkRepo(ctx); err != nil {
		return err
	}
	_, _, err := s.api.Repositories.UpdateActionsPermissions(ctx, repo.Owner, repo.Name,
		github.ActionsPermissionsRepository{Enabled: &enabled})
	if err != nil {
		return err
	}
	current, _, err := s.api.Repositories.GetActionsPermissions(ctx, repo.Owner, repo.Name)
	if err != nil {
		return err
	}
	if current == nil || current.Enabled == nil || current.GetEnabled() != enabled || enabled && !reflect.DeepEqual(current, before) {
		return fmt.Errorf("verify self-build Actions policy (enabled=%t): %w", enabled, ErrVerification)
	}

	return nil
}

func (s githubSelfBuild) setDefault(ctx context.Context, parent string) error {
	repo := s.repo
	current, err := s.checkRepo(ctx)
	if err != nil {
		return err
	}
	branch := s.branch()
	if current.GetDefaultBranch() != branch {
		_, _, err = s.api.Repositories.Edit(ctx, repo.Owner, repo.Name, &github.Repository{DefaultBranch: &branch})
		if err != nil {
			return err
		}
		current, err = s.checkRepo(ctx)
		if err != nil {
			return err
		}
	}
	ref, _, err := s.api.Git.GetRef(ctx, repo.Owner, repo.Name, "heads/"+branch)
	if err != nil {
		return err
	}
	if current.GetDefaultBranch() != branch || ref.GetObject().GetSHA() != parent {
		return fmt.Errorf("verify seeded self-build parent: %w", ErrVerification)
	}

	return nil
}
