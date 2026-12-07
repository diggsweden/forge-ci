// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/xcode"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedCheckToolchainCmd() *cli.Command {
	return &cli.Command{
		Name:        "hosted-check-toolchain",
		Usage:       "verify the installed Go or Rust driver, Xcode and SDK on a native Mac",
		Description: "Check the reviewed build plan and toolchain lock, then compare the compiler's SHA-256 and version, native target, Xcode build, and macOS SDK. Emits a JSON observation. Does not install tools or run source code.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagProjectPlan, Required: true, Usage: "received JSON plan receipt"},
			&cli.StringFlag{Name: flagProjectPlanSHA, Required: true, Usage: "authorized SHA-256 of the plan object"},
			&cli.StringFlag{Name: "toolchain-lock", Required: true, Usage: "reviewed JSON toolchain lock"},
			&cli.StringFlag{Name: "compiler", Required: true, Usage: "absolute path to the provisioned go or real rustc executable"},
			&cli.StringFlag{Name: "developer-dir", Required: true, Usage: "absolute path to the trusted Xcode Contents/Developer directory"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-check-toolchain takes no positional arguments: %w", errs.ErrUsage)
			}

			call, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()

			receipt, err := xcode.CheckHostedMacOS(call, cmd.String(flagProjectPlan), cmd.String(flagProjectPlanSHA), cmd.String("toolchain-lock"), cmd.String("compiler"), cmd.String("developer-dir"))
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(receipt)
		},
	}
}
