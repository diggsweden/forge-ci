// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform_test

import (
	"testing"

	"github.com/diggsweden/forge-ci/internal/adapters/platform"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

func TestDetect_GitHub(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true")
	env.Setenv("GITLAB_CI", "")

	if got := platform.Detect(""); got != provider.ForgeGitHub {
		t.Errorf("Detect() = %q, want %q", got, provider.ForgeGitHub)
	}
}

func TestDetect_GitLab(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "")
	env.Setenv("GITLAB_CI", "true")

	if got := platform.Detect(""); got != provider.ForgeGitLab {
		t.Errorf("Detect() = %q, want %q", got, provider.ForgeGitLab)
	}
}

func TestDetect_Local(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "")
	env.Setenv("GITLAB_CI", "")

	if got := platform.Detect(""); got != provider.ForgeLocal {
		t.Errorf("Detect() = %q, want %q", got, provider.ForgeLocal)
	}
}

func TestDetect_GitHubWinsOverGitLab(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true")
	env.Setenv("GITLAB_CI", "true")

	if got := platform.Detect(""); got != provider.ForgeGitHub {
		t.Errorf("Detect() = %q, want GitHub when both set", got)
	}
}

// TestDetect_Forgejo_WinsOverGitHubMasquerade covers the FORGE axis: a
// Forgejo runner marker means "talk to Forgejo, not api.github.com".
//
// Forgejo's act_runner sets GITHUB_ACTIONS=true, so the Forgejo signal must
// be probed before the GitHub branch.
func TestDetect_Forgejo_WinsOverGitHubMasquerade(t *testing.T) {
	cases := map[string]string{
		"FORGEJO_ACTIONS": "true",
		"GITEA_ACTIONS":   "true",
		"FORGEJO_OUTPUT":  "/tmp/out",
	}
	for signal, value := range cases {
		t.Run(signal, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", "true")
			env.Setenv("GITLAB_CI", "")
			env.Setenv(signal, value)

			if got := platform.Detect(""); got != provider.ForgeForgejo {
				t.Errorf("Detect() = %q, want Forgejo with %s set", got, signal)
			}
		})
	}
}

// TestDetectRunner_IdentityIsNotTarget covers the RUNNER axis, which asks a
// different question: not "which forge do I call" but "whose runner am I
// executing on". Only markers a runner injects about ITSELF may answer it.
//
// Answering both with one predicate makes a GitHub runner claim to be a Forgejo
// one as soon as a Forgejo TARGET is named. That has two heads: RunnerKind picks
// the output dialect, so the run silently loses its GitHub annotations, log
// groups and job summaries; and $GITHUB_TOKEN looks like a Forgejo credential to
// the token chain.
func TestDetectRunner_IdentityIsNotTarget(t *testing.T) {
	runnerMarkers := map[string]string{
		"FORGEJO_ACTIONS": "true",
		"GITEA_ACTIONS":   "true",
		// The runner-provided step-output sink: a path only a Forgejo
		// runner has any reason to create.
		"FORGEJO_OUTPUT": "/tmp/out",
	}
	for signal, value := range runnerMarkers {
		t.Run("runner marker "+signal, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", "true")
			env.Setenv("GITLAB_CI", "")
			env.Setenv(signal, value)

			if got := platform.DetectRunner(""); got != provider.RunnerForgejo {
				t.Errorf("DetectRunner() = %q, want RunnerForgejo for %s", got, signal)
			}
		})
	}

	// A stray Forgejo target variable on a GitHub runner names neither the
	// runner nor the forge: the run keeps GitHub's dialect and API.
	targetOnly := map[string]string{
		"FORGEJO_SERVER_URL": "https://third-party.example",
		"FORGEJO_REPOSITORY": "owner/repo",
	}
	for signal, value := range targetOnly {
		t.Run("target var "+signal, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", "true")
			env.Setenv("GITLAB_CI", "")
			env.Setenv(signal, value)

			if got := platform.DetectRunner(""); got != provider.RunnerGitHub {
				t.Errorf("DetectRunner() = %q, want RunnerGitHub: %s names a TARGET,"+
					" not the runner we execute on", got, signal)
			}

			if got := platform.Detect(""); got != provider.ForgeGitHub {
				t.Errorf("Detect() = %q, want GitHub with %s set", got, signal)
			}
		})
	}
}

func TestDetectRunner_IdentifiesGitHubGitLabAndLocal(t *testing.T) {
	cases := []struct {
		name   string
		github string
		gitlab string
		want   provider.RunnerKind
	}{
		{"github", "true", "", provider.RunnerGitHub},
		{"gitlab", "", "true", provider.RunnerGitLab},
		{"local", "", "", provider.RunnerLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", tc.github)
			env.Setenv("GITLAB_CI", tc.gitlab)

			if got := platform.DetectRunner(""); got != tc.want {
				t.Errorf("DetectRunner() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetect_ProviderOverride(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true") // would auto-detect GitHub
	env.Setenv("GITLAB_CI", "")
	env.Setenv("FORGE_CI_PROVIDER", "forgejo")

	if got := platform.Detect(""); got != provider.ForgeForgejo {
		t.Errorf("Detect() = %q, want Forgejo from override", got)
	}
}

func TestDetect_ProviderOverride_InvalidFallsBackToAuto(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true")
	env.Setenv("GITLAB_CI", "")
	env.Setenv("FORGE_CI_PROVIDER", "bananas")

	if got := platform.Detect(""); got != provider.ForgeGitHub {
		t.Errorf("Detect() = %q, want GitHub when override invalid", got)
	}
}

func TestDetectRunner_Override(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "")
	env.Setenv("GITLAB_CI", "")
	env.Setenv("FORGE_CI_RUNNER", "forgejo")

	if got := platform.DetectRunner(""); got != provider.RunnerForgejo {
		t.Errorf("DetectRunner() = %q, want RunnerForgejo from override", got)
	}
}

// TestDetect_ForgejoTargetVariablesNameNoForge pins that a Forgejo target
// variable redirects no runner: the detected forge is the runner's own, and a
// job acting on Forgejo from another runner says so with --provider.
// docs/providers.md states this rule.
func TestDetect_ForgejoTargetVariablesNameNoForge(t *testing.T) {
	for _, testCase := range []struct {
		name           string
		github, gitlab string
		want           provider.ForgeAPI
	}{
		{"github runner", "true", "", provider.ForgeGitHub},
		{"gitlab runner", "", "true", provider.ForgeGitLab},
		{"no runner", "", "", provider.ForgeLocal},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", testCase.github)
			env.Setenv("GITLAB_CI", testCase.gitlab)
			env.Setenv("FORGEJO_SERVER_URL", "https://forge.example")
			env.Setenv("FORGEJO_REPOSITORY", "org/repo")

			if got := platform.Detect(""); got != testCase.want {
				t.Errorf("Detect() = %q, want %q", got, testCase.want)
			}
		})
	}
}

// TestDetect_OverridesAreCaseInsensitiveAndMarkersExact: an operator typing
// "GitLab" into the override gets GitLab, while a runner marker is only the
// literal "true" the runners set, so "True" or "1" does not claim a forge.
func TestDetect_OverridesAreCaseInsensitiveAndMarkersExact(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true")
	env.Setenv("GITLAB_CI", "")
	env.Setenv("FORGE_CI_PROVIDER", "GitLab")
	env.Setenv("FORGE_CI_RUNNER", " FORGEJO ")

	if got := platform.Detect(""); got != provider.ForgeGitLab {
		t.Errorf("Detect() = %q, want GitLab from a mixed-case override", got)
	}

	if got := platform.DetectRunner(""); got != provider.RunnerForgejo {
		t.Errorf("DetectRunner() = %q, want Forgejo from a padded upper-case override", got)
	}

	for _, marker := range []string{"True", "1", "yes"} {
		env := testenv.New(t)
		env.Setenv("FORGE_CI_PROVIDER", "")
		env.Setenv("FORGE_CI_RUNNER", "")
		env.Setenv("GITLAB_CI", "")
		env.Setenv("GITHUB_ACTIONS", marker)

		if got := platform.Detect(""); got != provider.ForgeLocal {
			t.Errorf("GITHUB_ACTIONS=%q: Detect() = %q, want local; the marker must be exactly \"true\"", marker, got)
		}
	}
}

// TestDetect_StatedOverrideWinsOverEnvironment pins how the argument and the
// variable relate: the root flag is passed in, and only an empty argument
// defers to FORGE_CI_PROVIDER / FORGE_CI_RUNNER. "auto" on the command line
// asks for detection even when the variable names a platform.
func TestDetect_StatedOverrideWinsOverEnvironment(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		override   string
		wantForge  provider.ForgeAPI
		wantRunner provider.RunnerKind
	}{
		{"empty defers to the variable", "", provider.ForgeGitLab, provider.RunnerGitLab},
		{"stated value wins", "local", provider.ForgeLocal, provider.RunnerLocal},
		{"auto detects", "auto", provider.ForgeGitHub, provider.RunnerGitHub},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			env := testenv.New(t)
			env.Setenv("GITHUB_ACTIONS", "true")
			env.Setenv("GITLAB_CI", "")
			env.Setenv("FORGE_CI_PROVIDER", "gitlab")
			env.Setenv("FORGE_CI_RUNNER", "gitlab")

			if got := platform.Detect(testCase.override); got != testCase.wantForge {
				t.Errorf("Detect(%q) = %q, want %q", testCase.override, got, testCase.wantForge)
			}

			if got := platform.DetectRunner(testCase.override); got != testCase.wantRunner {
				t.Errorf("DetectRunner(%q) = %q, want %q", testCase.override, got, testCase.wantRunner)
			}
		})
	}
}
