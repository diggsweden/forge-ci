// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedUnpackCmd() *cli.Command {
	return &cli.Command{
		Name:        "hosted-unpack",
		Usage:       "verify a received build plan, toolchain lock and source bundle before extraction",
		Description: "Require the expected plan SHA-256 from the authorized request, not from the received files. Verify and extract source into a new private destination. Does not install toolchains or run project code.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagProjectPlan, Required: true, Usage: "received JSON plan receipt"},
			&cli.StringFlag{Name: flagProjectPlanSHA, Required: true, Usage: "authorized SHA-256 of the plan object"},
			&cli.StringFlag{Name: "bundle", Required: true, Usage: "received source tar archive"},
			&cli.StringFlag{Name: "toolchain-lock", Required: true, Usage: "received toolchain lock file"},
			&cli.StringFlag{Name: "destination", Required: true, Usage: "new private directory to hold the verified source"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-unpack takes no positional arguments: %w", errs.ErrUsage)
			}

			destination := cmd.String("destination")

			plan, err := git.UnpackHostedSource(ctx, cmd.String(flagProjectPlan), cmd.String(flagProjectPlanSHA), cmd.String("bundle"), cmd.String("toolchain-lock"), destination)
			if err != nil {
				return err
			}

			_, err = fmt.Fprintf(cmd.Root().Writer, "Verified source commit %s for %s in %s\n", plan.Request.SourceCommit, plan.Request.Target, filepath.Join(destination, "source"))

			return err
		},
	}
}
