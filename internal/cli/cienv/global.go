// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cienv

import (
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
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

// GlobalFlags returns the root's run-fact flags, bound to the run-context
// chains in their precedence order. On a runner only the names that runner
// injects count (runcontext.Var.Shadowed), so only the flag itself moves a
// command to another repository or server, another forge's included.
func GlobalFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:    FlagRepository,
			Sources: Repository(),
			Usage:   `forge repository the command acts for, "owner/repo" or "group/project[/sub]" (default: the run's own; on a runner only the runner's own variables count, off one also $REPOSITORY, $CI_REPO and $FORGEJO_REPO)`,
		},
		&cli.StringFlag{
			Name:    FlagServerURL,
			Sources: ServerURL(),
			Usage:   "forge base URL, e.g. https://forge.example (default: the run's own; on a runner only the runner's own variables count, off one also $FORGEJO_SERVER)",
		},
	}
}

// RepositoryOf returns the global --repository: the flag, else the run's own.
func RepositoryOf(cmd *cli.Command) string { return cmd.String(FlagRepository) }

// ServerURLOf returns the global --server-url: the flag, else the run's own.
func ServerURLOf(cmd *cli.Command) string { return cmd.String(FlagServerURL) }

// RequireRepository returns the global --repository of a command that cannot
// work without one, and a usage error naming every source when none is set.
func RequireRepository(cmd *cli.Command) (string, error) {
	return require(RepositoryOf(cmd), FlagRepository, runcontext.Repository())
}

// RequireServerURL returns the global --server-url of a command that cannot
// work without one, and a usage error naming every source when none is set.
func RequireServerURL(cmd *cli.Command) (string, error) {
	return require(ServerURLOf(cmd), FlagServerURL, runcontext.ServerURL())
}

func require(value, flag string, from runcontext.Var) (string, error) {
	if value == "" {
		return "", fmt.Errorf("the global --%s is not set, and neither is %s: %w", flag, from, errs.ErrUsage)
	}

	return value, nil
}
