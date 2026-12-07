// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package runcontext_test

import (
	"maps"
	"testing"

	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// On a runner, the repository and server the runner names for its own run
// win over the bare names the orchestration layer sets. A stray $REPOSITORY
// must not move a release or a deletion to another repository.
func TestWhereConcepts_RunnerValueWinsOverOrchestratedNames(t *testing.T) {
	t.Parallel()

	stray := map[string]string{
		"REPOSITORY": "evil/repo", "CI_REPO": "evil/repo", "FORGEJO_REPO": "evil/repo",
		"REPOSITORY_OWNER": "evil", "FORGEJO_SERVER": "https://evil.example",
	}

	for _, tc := range []struct {
		runner              string
		env                 map[string]string
		repo, owner, server string
	}{
		{
			runner: "forgejo",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true",
				"FORGEJO_REPOSITORY": "own/repo", "GITHUB_REPOSITORY": "own/repo",
				"FORGEJO_REPOSITORY_OWNER": "own", "FORGEJO_SERVER_URL": "https://forge.example",
			},
			repo: "own/repo", owner: "own", server: "https://forge.example",
		},
		{
			// An old Forgejo runner without its own marker reads as
			// GitHub-compatible: its GITHUB_* aliases still win.
			runner: "forgejo without marker",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "own/repo",
				"GITHUB_REPOSITORY_OWNER": "own", "GITHUB_SERVER_URL": "https://forge.example",
			},
			repo: "own/repo", owner: "own", server: "https://forge.example",
		},
		{
			runner: "github",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "own/repo",
				"GITHUB_REPOSITORY_OWNER": "own", "GITHUB_SERVER_URL": "https://github.com",
			},
			repo: "own/repo", owner: "own", server: "https://github.com",
		},
		{
			runner: "gitlab",
			env: map[string]string{
				"GITLAB_CI": "true", "CI_PROJECT_PATH": "group/sub/own",
				"CI_PROJECT_NAMESPACE": "group/sub", "CI_SERVER_URL": "https://gitlab.example",
			},
			repo: "group/sub/own", owner: "group/sub", server: "https://gitlab.example",
		},
	} {
		t.Run(tc.runner, func(t *testing.T) {
			t.Parallel()

			values := maps.Clone(tc.env)
			maps.Copy(values, stray)

			for _, check := range []struct {
				v    runcontext.Var
				want string
			}{
				{runcontext.Repository(), tc.repo},
				{runcontext.RepositoryOwner(), tc.owner},
				{runcontext.ServerURL(), tc.server},
			} {
				if got := check.v.Resolve(env(values)); got != check.want {
					t.Errorf("%s = %q, want the runner's %q", check.v.Concept, got, check.want)
				}
			}
		})
	}
}

// Another forge's native name still names a cross-forge target on a runner:
// a GitHub job that sets $FORGEJO_SERVER_URL means to talk to that Forgejo.
// Credential keeps the runner's own token off it.
func TestWhereConcepts_ForeignForgeNameStillTargets(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "own/repo",
		"FORGEJO_SERVER_URL": "https://forge.example", "FORGEJO_REPOSITORY": "target/repo",
	}

	if got := runcontext.ServerURL().Resolve(env(values)); got != "https://forge.example" {
		t.Errorf("server url = %q, want the Forgejo target", got)
	}

	if got := runcontext.Repository().Resolve(env(values)); got != "target/repo" {
		t.Errorf("repository = %q, want the Forgejo target", got)
	}
}

// Off a runner (a command run by hand), the orchestrated names still apply.
func TestWhereConcepts_OrchestratedNamesApplyWithoutRunner(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"REPOSITORY": "chosen/repo", "GITHUB_REPOSITORY": "other/repo",
		"REPOSITORY_OWNER": "chosen", "FORGEJO_SERVER": "https://chosen.example",
	}

	for _, check := range []struct {
		v    runcontext.Var
		want string
	}{
		{runcontext.Repository(), "chosen/repo"},
		{runcontext.RepositoryOwner(), "chosen"},
		{runcontext.ServerURL(), "https://chosen.example"},
	} {
		if got := check.v.Resolve(env(values)); got != check.want {
			t.Errorf("%s = %q, want %q", check.v.Concept, got, check.want)
		}
	}
}

// A runner that injects nothing for the concept leaves the orchestrated name
// in charge: there is no runner value to win.
func TestWhereConcepts_RunnerWithoutValueKeepsOrchestratedName(t *testing.T) {
	t.Parallel()

	values := map[string]string{"GITHUB_ACTIONS": "true", "REPOSITORY": "chosen/repo"}
	if got := runcontext.Repository().Resolve(env(values)); got != "chosen/repo" {
		t.Errorf("repository = %q, want chosen/repo", got)
	}
}

// Selector concepts keep "most deliberate wins": a workflow names the tag or
// ref it means even on a runner.
func TestSelectorConcepts_OrchestratedNameStillWins(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REF_NAME": "main", "TAG_NAME": "v1.2.3", "REF_NAME": "release",
	}

	if got := runcontext.Tag().Resolve(env(values)); got != "v1.2.3" {
		t.Errorf("tag = %q, want v1.2.3", got)
	}

	if got := runcontext.RefName().Resolve(env(values)); got != "release" {
		t.Errorf("ref name = %q, want release", got)
	}
}
