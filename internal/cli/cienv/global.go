// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cienv

import (
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/platform"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// The run facts every command takes from the forge it runs on. They are
// global flags of the root, not flags of each command: the forge already
// names its repository and its base URL in the run's environment, so a
// workflow passes neither, and a person running a command by hand, or a job
// acting for another repository, overrides one once, before or after the
// command name.
const (
	FlagRepository = "repository"
	FlagServerURL  = "server-url"
)

// GlobalFlags returns the root's run-fact flags. They have no environment
// source of their own: the flag is what the command line states, and its
// default is the own value of the forge the command acts on (RepositoryOf,
// ResolveServerURL).
func GlobalFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:  FlagRepository,
			Usage: `forge repository the command acts for, "owner/repo" or "group/project[/sub]" (default: the selected forge's own; on its runner the runner's $GITHUB_REPOSITORY, $CI_PROJECT_PATH or $FORGEJO_REPOSITORY, off a runner also $REPOSITORY, $CI_REPO and $FORGEJO_REPO)`,
		},
		&cli.StringFlag{
			Name:  FlagServerURL,
			Usage: "forge base URL, e.g. https://forge.example (default: the selected forge's own: $GITHUB_SERVER_URL else https://github.com, $CI_SERVER_URL else https://gitlab.com, $FORGEJO_SERVER_URL; required for a --provider other than the runner's forge)",
		},
	}
}

// RepositoryOf returns the global --repository: the flag, else the selected
// forge's own repository ("" when it has none here).
func RepositoryOf(cmd *cli.Command) string {
	if cmd != nil {
		if repository := cmd.String(FlagRepository); repository != "" {
			return repository
		}
	}

	if forge, ok := selectedForge(cmd); ok {
		return forge.Repository(os.Getenv)
	}

	return runcontext.Repository().Resolve(os.Getenv)
}

// ServerURLOf returns the global --server-url: the flag, else the selected
// forge's own server; "" when it has none here, including on another forge's
// runner, where ResolveServerURL says why.
func ServerURLOf(cmd *cli.Command) string {
	server, _ := ResolveServerURL(cmd)

	return server
}

// ResolveServerURL is the run's one resolution of the server a command acts
// on: the global --server-url, else the selected forge's own server
// (runcontext.Forge). On a runner of another forge than the one --provider
// selects it refuses: the runner's server is not that forge's, and that
// forge's token must not be sent there. Empty with no error when the forge
// has no server here, as Forgejo off a runner with none named. A nil cmd
// resolves the default of the detected forge.
func ResolveServerURL(cmd *cli.Command) (string, error) {
	if cmd != nil {
		if server := cmd.String(FlagServerURL); server != "" {
			return server, nil
		}
	}

	forge, ok := selectedForge(cmd)
	if !ok {
		return runcontext.ServerURL().Resolve(os.Getenv), nil
	}

	if forge.OnAnotherRunner(os.Getenv) {
		return "", fmt.Errorf("this runner's own server is not a %s server, so acting on %s takes the global --%s naming one: %w",
			forge, forge, FlagServerURL, errs.ErrUsage)
	}

	return forge.ServerURL(os.Getenv), nil
}

// selectedForge returns the own names of the forge cmd acts on: the root
// --provider (or $FORGE_CI_PROVIDER), else the detected forge. False for the
// local platform, which has no forge of its own and reads the run's target.
func selectedForge(cmd *cli.Command) (runcontext.Forge, bool) {
	var stated string
	if cmd != nil {
		stated = cmd.Root().String("provider")
	}

	switch platform.Detect(stated) {
	case provider.ForgeGitHub:
		return runcontext.GitHub(), true
	case provider.ForgeGitLab:
		return runcontext.GitLab(), true
	case provider.ForgeForgejo:
		return runcontext.Forgejo(), true
	case provider.ForgeLocal:
	}

	return runcontext.Forge{}, false
}

// RequireRepository returns the global --repository of a command that cannot
// work without one, and a usage error naming its sources when none is set.
func RequireRepository(cmd *cli.Command) (string, error) {
	names := runcontext.Repository().String()
	if forge, ok := selectedForge(cmd); ok {
		names = forge.RepositoryNames()
	}

	return require(RepositoryOf(cmd), FlagRepository, names)
}

// RequireServerURL returns the global --server-url of a command that cannot
// work without one, and a usage error naming its sources when none is set.
func RequireServerURL(cmd *cli.Command) (string, error) {
	server, err := ResolveServerURL(cmd)
	if err != nil {
		return "", err
	}

	names := runcontext.ServerURL().String()
	if forge, ok := selectedForge(cmd); ok {
		names = forge.ServerURLNames()
	}

	return require(server, FlagServerURL, names)
}

func require(value, flag, from string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("the global --%s is not set, and neither is %s: %w", flag, from, errs.ErrUsage)
	}

	return value, nil
}
