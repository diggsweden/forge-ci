// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package runcontext_test

import (
	"testing"

	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// A forge's default server and repository come from its own names only: on
// its runner the runner's, on another forge's runner none, and off a runner
// its own names, else its public server. Every forge's names are set here, so
// a forge that read another's would show it.
func TestForge_DefaultsComeFromTheForgesOwnNames(t *testing.T) {
	t.Parallel()

	names := map[string]string{
		"GITHUB_SERVER_URL": "https://github.example", "GITHUB_REPOSITORY": "gh/repo",
		"CI_SERVER_URL": "https://gitlab.example", "CI_PROJECT_PATH": "gl/repo",
		"FORGEJO_SERVER_URL": "https://forgejo.example", "FORGEJO_REPOSITORY": "fj/repo",
	}
	runners := map[string]map[string]string{
		"off a runner":   {},
		"github runner":  {"GITHUB_ACTIONS": "true"},
		"gitlab runner":  {"GITLAB_CI": "true"},
		"forgejo runner": {"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true"},
	}

	for _, tc := range []struct {
		forge        runcontext.Forge
		runner       string
		server, repo string
	}{
		{runcontext.GitHub(), "off a runner", "https://github.example", "gh/repo"},
		{runcontext.GitHub(), "github runner", "https://github.example", "gh/repo"},
		{runcontext.GitHub(), "gitlab runner", "", ""},
		{runcontext.GitHub(), "forgejo runner", "", ""},
		{runcontext.GitLab(), "off a runner", "https://gitlab.example", "gl/repo"},
		{runcontext.GitLab(), "gitlab runner", "https://gitlab.example", "gl/repo"},
		{runcontext.GitLab(), "github runner", "", ""},
		{runcontext.GitLab(), "forgejo runner", "", ""},
		{runcontext.Forgejo(), "off a runner", "https://forgejo.example", "fj/repo"},
		{runcontext.Forgejo(), "forgejo runner", "https://forgejo.example", "fj/repo"},
		{runcontext.Forgejo(), "github runner", "", ""},
		{runcontext.Forgejo(), "gitlab runner", "", ""},
	} {
		t.Run(tc.forge.String()+" "+tc.runner, func(t *testing.T) {
			t.Parallel()

			env := func(key string) string {
				if value, ok := runners[tc.runner][key]; ok {
					return value
				}

				return names[key]
			}

			if got := tc.forge.ServerURL(env); got != tc.server {
				t.Errorf("server = %q, want %q", got, tc.server)
			}

			if got := tc.forge.Repository(env); got != tc.repo {
				t.Errorf("repository = %q, want %q", got, tc.repo)
			}

			if want := tc.runner != "off a runner" && tc.server == ""; tc.forge.OnAnotherRunner(env) != want {
				t.Errorf("OnAnotherRunner = %v, want %v", !want, want)
			}
		})
	}
}

// Off a runner a forge with a public server defaults to it; Forgejo has none.
// The GITHUB_* aliases a Forgejo runner sets count for Forgejo only there:
// off a runner they are GitHub's.
func TestForge_PublicServersAndRunnerAliases(t *testing.T) {
	t.Parallel()

	none := func(string) string { return "" }
	if got := runcontext.GitHub().ServerURL(none); got != "https://github.com" {
		t.Errorf("GitHub default = %q", got)
	}

	if got := runcontext.GitLab().ServerURL(none); got != "https://gitlab.com" {
		t.Errorf("GitLab default = %q", got)
	}

	if got := runcontext.Forgejo().ServerURL(none); got != "" {
		t.Errorf("Forgejo default = %q, want none", got)
	}

	aliases := map[string]string{"GITHUB_SERVER_URL": "https://forge.example", "GITHUB_REPOSITORY": "own/repo"}
	offRunner := func(key string) string { return aliases[key] }
	onRunner := func(key string) string {
		if key == "GITHUB_ACTIONS" || key == "FORGEJO_ACTIONS" {
			return "true"
		}

		return aliases[key]
	}

	if got := runcontext.Forgejo().ServerURL(offRunner); got != "" {
		t.Errorf("off a runner Forgejo read GitHub's server %q", got)
	}

	if got, repo := runcontext.Forgejo().ServerURL(onRunner), runcontext.Forgejo().Repository(onRunner); got != "https://forge.example" || repo != "own/repo" {
		t.Errorf("on a Forgejo runner its aliases = %q, %q", got, repo)
	}
}
