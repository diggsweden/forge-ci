// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"io"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/cli/clitoken"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedFetchCmd() *cli.Command {
	return &cli.Command{
		Name: "fetch", Usage: "save the verified result of one exact hosted run",
		Description: "Read the original hosted dispatch receipt. Save a verified smoke ZIP, or stage a verified unsigned project binary with an independently authorized plan. Project verification is not signed provenance. Optionally wait; never dispatches or executes the artifact.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "receipt", Required: true, Usage: "local JSON receipt from hosted dispatch"},
			&cli.StringFlag{Name: flagOutput, Required: true, Usage: "new output file (smoke ZIP or unsigned project binary)"},
			&cli.StringFlag{Name: flagProjectPlan, Usage: "local build plan receipt for a project run"},
			&cli.StringFlag{Name: flagProjectPlanSHA, Usage: "independently authorized project plan object digest"},
			&cli.StringFlag{Name: "token-file", Required: true, Usage: "explicit GitHub Actions read credential file, or - for stdin"},
			&cli.DurationFlag{Name: "wait", Usage: "wait for this exact run to complete, up to 30m (default: do not wait)"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted fetch takes no positional arguments: %w", errs.ErrUsage)
			}

			if err := ctx.Err(); err != nil {
				return err
			}

			receipt, err := readHostedDispatchReceipt(cmd.String("receipt"))
			if err != nil {
				return err
			}

			token, err := clitoken.Resolve(cmd)
			if err != nil {
				return err
			}

			var result github.HostedArtifactReceipt

			if receipt.PlanSHA256 != "" || cmd.IsSet(flagProjectPlan) || cmd.IsSet(flagProjectPlanSHA) {
				if cmd.String(flagProjectPlan) == "" || cmd.String(flagProjectPlanSHA) == "" {
					return fmt.Errorf("project fetch requires --project-plan and --project-plan-sha256: %w", errs.ErrUsage)
				}

				planBytes, readErr := readHostedReceiptFile(cmd.String(flagProjectPlan))
				if readErr != nil {
					return readErr
				}

				result, err = github.FetchHostedProject(ctx, receipt, cmd.String(flagOutput), token, cmd.Duration("wait"), planBytes, cmd.String(flagProjectPlanSHA))
			} else {
				result, err = github.FetchHostedSmoke(ctx, receipt, cmd.String(flagOutput), token, cmd.Duration("wait"))
			}

			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(result)
		},
	}
}

func readHostedDispatchReceipt(path string) (github.HostedSmokeReceipt, error) {
	data, err := readHostedReceiptFile(path)
	if err != nil {
		return github.HostedSmokeReceipt{}, err
	}

	var receipt github.HostedSmokeReceipt
	if json.Unmarshal(data, &receipt) != nil {
		return github.HostedSmokeReceipt{}, fmt.Errorf("invalid dispatch receipt: %w", errs.ErrUsage)
	}

	return receipt, nil
}

func readHostedReceiptFile(path string) ([]byte, error) {
	const limit = 16 << 10

	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("receipt must be a small regular file: %w", errs.ErrUsage)
	}

	f, err := cliio.OpenRegularNoFollow(path)
	if err != nil {
		return nil, err
	}

	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, fmt.Errorf("could not read bounded receipt: %w", errs.ErrUsage)
	}

	return data, nil
}
