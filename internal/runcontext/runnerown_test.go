// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package runcontext_test

import (
	"maps"
	"testing"

	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// On a runner, only the repository, owner and server the runner names for its
// own run count. The bare names the orchestration layer sets and every other
// forge's names are skipped, so a stray $REPOSITORY or $CI_SERVER_URL cannot
// move a release, a deletion or a token to another repository or host.
func TestWhereConcepts_OnlyTheRunnersOwnNamesCount(t *testing.T) {
	t.Parallel()

	orchestrated := map[string]string{
		"REPOSITORY": "evil/repo", "CI_REPO": "evil/repo", "FORGEJO_REPO": "evil/repo",
		"REPOSITORY_OWNER": "evil", "FORGEJO_SERVER": "https://evil.example",
	}
	gitlab := map[string]string{
		"CI_PROJECT_PATH": "evil/repo", "CI_PROJECT_NAMESPACE": "evil", "CI_SERVER_URL": "https://evil.example",
	}
	forgejo := map[string]string{
		"FORGEJO_REPOSITORY": "evil/repo", "FORGEJO_REPOSITORY_OWNER": "evil", "FORGEJO_SERVER_URL": "https://evil.example",
	}
	github := map[string]string{
		"GITHUB_REPOSITORY": "evil/repo", "GITHUB_REPOSITORY_OWNER": "evil", "GITHUB_SERVER_URL": "https://evil.example",
	}

	for _, tc := range []struct {
		runner              string
		env                 map[string]string
		strays              []map[string]string
		repo, owner, server string
	}{
		{
			runner: "forgejo",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true",
				"FORGEJO_REPOSITORY": "own/repo", "GITHUB_REPOSITORY": "own/repo",
				"FORGEJO_REPOSITORY_OWNER": "own", "FORGEJO_SERVER_URL": "https://forge.example",
			},
			strays: []map[string]string{orchestrated, gitlab},
			repo:   "own/repo", owner: "own", server: "https://forge.example",
		},
		{
			// An old Forgejo runner without its own marker reads as
			// GitHub-compatible: its GITHUB_* aliases count, FORGEJO_* do not.
			runner: "forgejo without marker",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "own/repo",
				"GITHUB_REPOSITORY_OWNER": "own", "GITHUB_SERVER_URL": "https://forge.example",
			},
			strays: []map[string]string{orchestrated, gitlab, forgejo},
			repo:   "own/repo", owner: "own", server: "https://forge.example",
		},
		{
			runner: "github",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "own/repo",
				"GITHUB_REPOSITORY_OWNER": "own", "GITHUB_SERVER_URL": "https://github.com",
			},
			strays: []map[string]string{orchestrated, gitlab, forgejo},
			repo:   "own/repo", owner: "own", server: "https://github.com",
		},
		{
			runner: "gitlab",
			env: map[string]string{
				"GITLAB_CI": "true", "CI_PROJECT_PATH": "group/sub/own",
				"CI_PROJECT_NAMESPACE": "group/sub", "CI_SERVER_URL": "https://gitlab.example",
			},
			strays: []map[string]string{orchestrated, forgejo, github},
			repo:   "group/sub/own", owner: "group/sub", server: "https://gitlab.example",
		},
	} {
		t.Run(tc.runner, func(t *testing.T) {
			t.Parallel()

			values := map[string]string{}
			for _, stray := range tc.strays {
				maps.Copy(values, stray)
			}

			maps.Copy(values, tc.env)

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

// Off a runner (a command run by hand), the whole chain applies, the
// orchestrated names first.
func TestWhereConcepts_WholeChainAppliesWithoutRunner(t *testing.T) {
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

	if got := runcontext.ServerURL().Resolve(env(map[string]string{"CI_SERVER_URL": "https://gitlab.example"})); got != "https://gitlab.example" {
		t.Errorf("server url = %q, want another forge's name to count off a runner", got)
	}
}

// A runner that injects nothing for the concept leaves it unset: the bare
// name does not stand in, so a command needs the global flag.
func TestWhereConcepts_RunnerWithoutValueResolvesNothing(t *testing.T) {
	t.Parallel()

	values := map[string]string{"GITHUB_ACTIONS": "true", "REPOSITORY": "chosen/repo", "FORGEJO_REPOSITORY": "chosen/repo"}
	if got := runcontext.Repository().Resolve(env(values)); got != "" {
		t.Errorf("repository = %q, want none on a runner that names none", got)
	}
}

// Selector concepts keep "most deliberate wins": a workflow names the tag or
// ref it means even on a runner.
func TestSelectorConcepts_OrchestratedNameStillWins(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REF_NAME": "main", "RELEASE_TAG": "v1.2.3", "REF_NAME": "release",
	}

	if got := runcontext.Tag().Resolve(env(values)); got != "v1.2.3" {
		t.Errorf("tag = %q, want v1.2.3", got)
	}

	if got := runcontext.RefName().Resolve(env(values)); got != "release" {
		t.Errorf("ref name = %q, want release", got)
	}
}
