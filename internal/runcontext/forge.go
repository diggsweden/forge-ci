// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package runcontext

// Forge is one forge's own names for where a command acts: the server and
// repository its runner injects, the names a person sets for it by hand, and
// its public server where it has one.
//
// It is what a command acting on THAT forge defaults to. The forge-neutral
// ServerURL and Repository chains name the run's own target whatever forge it
// is; read for a forge selected with --provider they would hand that forge's
// adapter another forge's server, and the forge's token with it (a
// deliberately set $GITLAB_TOKEN to github.com, $GH_TOKEN to a GitLab host).
// Here a forge's default comes from its own names only:
//
//   - on its own runner, the names that runner injects;
//   - on another forge's runner, nothing: the runner names its own forge's
//     server, so acting on this one takes the global --server-url;
//   - off a runner, the names a person sets for it, else its public server.
type Forge struct {
	name         string
	runner       func(env func(string) string) bool
	server       Var
	repository   Var
	publicServer string
}

// GitHub is GitHub's own names: $GITHUB_SERVER_URL and $GITHUB_REPOSITORY,
// counted on a GitHub runner only (a Forgejo runner sets them as aliases of
// its own), and github.com.
func GitHub() Forge {
	return Forge{
		name:         "GitHub",
		runner:       gitHubRunner,
		server:       runnerOwn(Var{Concept: "GitHub server url", Names: []Name{gitHubRunnerInjected("GITHUB_SERVER_URL")}}),
		repository:   runnerOwn(Var{Concept: "GitHub repository", Names: append(neutralRepositoryNames(), gitHubRunnerInjected("GITHUB_REPOSITORY"))}),
		publicServer: "https://github.com",
	}
}

// GitLab is GitLab's own names: $CI_SERVER_URL and $CI_PROJECT_PATH, and
// gitlab.com.
func GitLab() Forge {
	return Forge{
		name:         "GitLab",
		runner:       gitLabRunner,
		server:       runnerOwn(Var{Concept: "GitLab server url", Names: []Name{gitlabInjected("CI_SERVER_URL")}}),
		repository:   runnerOwn(Var{Concept: "GitLab repository", Names: append(neutralRepositoryNames(), gitlabInjected("CI_PROJECT_PATH"))}),
		publicServer: "https://gitlab.com",
	}
}

// Forgejo is Forgejo's own names: $FORGEJO_SERVER_URL and
// $FORGEJO_REPOSITORY, the FORGEJO_SERVER / FORGEJO_REPO aliases the
// forgejo-ci workflows set, and on a Forgejo runner the GITHUB_* aliases it
// sets for its own. Forgejo is self-hosted, so it has no public server to
// default to.
func Forgejo() Forge {
	return Forge{
		name:   "Forgejo",
		runner: ForgejoRunner,
		server: runnerOwn(Var{Concept: "Forgejo server url", Names: []Name{
			forgejoInjected("FORGEJO_SERVER_URL"), orchestrated("FORGEJO_SERVER"), forgejoAlias("GITHUB_SERVER_URL"),
		}}),
		repository: runnerOwn(Var{Concept: "Forgejo repository", Names: append(neutralRepositoryNames(),
			forgejoInjected("FORGEJO_REPOSITORY"), orchestrated("FORGEJO_REPO"), forgejoAlias("GITHUB_REPOSITORY"),
		)}),
	}
}

// neutralRepositoryNames are the forge-neutral names a person or the
// orchestration layer sets for the repository. On a runner they never count.
func neutralRepositoryNames() []Name {
	return []Name{orchestrated("REPOSITORY"), orchestrated("CI_REPO")}
}

// String is the forge's name, for messages.
func (f Forge) String() string { return f.name }

// OnAnotherRunner reports that env is a runner of another forge than f.
// There f has no default server: the runner's own is not f's.
func (f Forge) OnAnotherRunner(env func(string) string) bool {
	return OnRunner(env) && !f.runner(env)
}

// ServerURL resolves f's default server (see Forge), or "" when f has none
// here.
func (f Forge) ServerURL(env func(string) string) string {
	if f.OnAnotherRunner(env) {
		return ""
	}

	if server := f.server.Resolve(env); server != "" {
		return server
	}

	return f.publicServer
}

// Repository resolves f's default repository (see Forge), or "" when f has
// none here.
func (f Forge) Repository(env func(string) string) string {
	if f.OnAnotherRunner(env) {
		return ""
	}

	return f.repository.Resolve(env)
}

// ServerURLNames lists the names f's server is read from, for a "not set"
// diagnostic.
func (f Forge) ServerURLNames() string { return f.server.String() }

// RepositoryNames lists the names f's repository is read from, for a "not
// set" diagnostic.
func (f Forge) RepositoryNames() string { return f.repository.String() }

// gitHubRunner reports a GitHub runner: GitHub-Actions-compatible, and not
// Forgejo's act_runner, which sets the same marker.
func gitHubRunner(env func(string) string) bool {
	return env("GITHUB_ACTIONS") == valueTrue && !ForgejoRunner(env)
}

// gitLabRunner reports a GitLab runner.
func gitLabRunner(env func(string) string) bool { return env("GITLAB_CI") == valueTrue }

// forgejoAlias marks a GitHub name a Forgejo runner sets as an alias of its
// own value. It counts only on that runner: anywhere else it is GitHub's.
func forgejoAlias(key string) Name { return Name{Key: key, injected: ForgejoRunner, runnerOnly: true} }

// gitHubRunnerInjected marks a name a GitHub runner sets about its own run.
// Unlike githubInjected it does not count on Forgejo's act_runner, where the
// same name is Forgejo's alias.
func gitHubRunnerInjected(key string) Name { return Name{Key: key, injected: gitHubRunner} }
