// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/xcode"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const flagBinary = "binary"

func hostedVerifyBinaryCmd() *cli.Command {
	return &cli.Command{
		Name:        flagBinary,
		Usage:       "check the returned macOS binary against an authorized build plan",
		Description: "Without running the binary, check its Mach-O architecture, declared macOS deployment floor, and any independently expected SHA-256. Print a JSON receipt. This does not verify build provenance or sign a release.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagProjectPlan, Required: true, Usage: usageProjectPlan},
			&cli.StringFlag{Name: flagProjectPlanSHA, Required: true, Usage: usageProjectPlanSHA},
			&cli.StringFlag{Name: flagBinary, Required: true, Usage: "local path of the returned Mach-O binary"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-verify-binary takes no positional arguments: %w", errs.ErrUsage)
			}

			receipt, err := xcode.VerifyHostedBinary(ctx, cmd.String(flagProjectPlan), cmd.String(flagProjectPlanSHA), cmd.String(flagBinary))
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(receipt)
		},
	}
}
