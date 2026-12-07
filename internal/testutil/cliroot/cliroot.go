// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package cliroot runs one command tree under a root that carries the global
// run-fact flags, as forge-ci's own root does, for tests that build a single
// command rather than the whole CLI.
package cliroot

import (
	"context"

	urfavecli "github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli/cienv"
)

// Run runs args against cmd under a root holding the global --repository and
// --server-url. args reads as cmd.Run's would: args[0] stands for cmd, and the
// global flags may stand anywhere after it. The root writes where cmd would.
func Run(ctx context.Context, cmd *urfavecli.Command, args []string) error {
	if cmd.Name == "" {
		cmd.Name = "command"
	}

	root := &urfavecli.Command{
		Name:           "forge-ci",
		Flags:          cienv.GlobalFlags(),
		Commands:       []*urfavecli.Command{cmd},
		Writer:         cmd.Writer,
		ErrWriter:      cmd.ErrWriter,
		ExitErrHandler: func(context.Context, *urfavecli.Command, error) {},
	}

	if len(args) > 0 {
		args = append([]string{root.Name, cmd.Name}, args[1:]...)
	}

	return root.Run(ctx, args)
}
