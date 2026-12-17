// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/githubcontext"
	"github.com/google/go-github/v91/github"
)

func TestCheckLifecycleActors(t *testing.T) {
	d := &GitHubDriver{doc: &githubcontext.Context{}}
	d.doc.Actor.ID = 42
	repo := Repo{ID: 7}
	run := &github.WorkflowRun{
		ID:         new(int64(100)),
		Repository: &github.Repository{ID: new(int64(7))},
		Actor:      &github.User{ID: new(int64(42))},
	}
	releaseBy := func(id int64) []*github.RepositoryRelease {
		return []*github.RepositoryRelease{{Author: &github.User{ID: new(id)}}}
	}

	t.Setenv("FORGE_CI_E2E_ALLOW_SAME_RELEASE_ACTOR", "")
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(99)); err != nil {
		t.Fatalf("separate release writer rejected: %v", err)
	}
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(42)); err == nil {
		t.Fatal("same release writer accepted without explicit opt-in")
	}
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(0)); err == nil {
		t.Fatal("missing release writer accepted")
	}

	t.Setenv("FORGE_CI_E2E_ALLOW_SAME_RELEASE_ACTOR", "1")
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(42)); err != nil {
		t.Fatalf("same release writer rejected with opt-in: %v", err)
	}
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(99)); err == nil {
		t.Fatal("foreign release writer accepted with same-actor opt-in")
	}
	if err := d.checkLifecycleActors(repo, []*github.WorkflowRun{run}, releaseBy(0)); err == nil {
		t.Fatal("missing release writer accepted with opt-in")
	}
}
