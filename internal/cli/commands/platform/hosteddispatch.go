// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/cli/clitoken"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const (
	flagProjectPlan    = "project-plan"
	flagProjectPlanSHA = "project-plan-sha256"
)

func hostedDispatchCmd() *cli.Command {
	return &cli.Command{
		Name:  "hosted-dispatch",
		Usage: "check or dispatch a hosted smoke or reviewed project workflow",
		Description: "Verify the lender's immutable repository ID and exact workflow from platform hosted-init. Resolve the default branch, or require a reviewed tag and commit. " +
			"For a project build, provide both SHA-256 pins and a protected tag in a private lender. Print a JSON receipt. With --check-only, make read-only API calls. Otherwise dispatch once and return the run ID.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "lender-repository", Required: true, Usage: "GitHub OWNER/REPO of the lender"},
			&cli.Int64Flag{Name: "lender-repository-id", Required: true, Usage: "immutable GitHub repository ID"},
			&cli.StringFlag{Name: flagCommit, Usage: "full SHA that the chosen workflow ref must match; required with --tag"},
			&cli.StringFlag{Name: "tag", Usage: "operator-protected lightweight lender tag instead of the default branch"},
			&cli.StringFlag{Name: flagProjectPlanSHA, Usage: "authorized project build plan object digest; enables project mode with --workflow-sha256"},
			&cli.StringFlag{Name: "workflow-sha256", Usage: "SHA-256 of the reviewed forge-ci-hosted-project.yml bytes"},
			&cli.StringFlag{Name: "target", Value: "darwin/arm64", Usage: "darwin/arm64, darwin/amd64 or linux/amd64"},
			&cli.BoolFlag{Name: "check-only", Usage: "verify the installation without starting a job"},
			&cli.StringFlag{Name: "token-file", Required: true, Usage: "explicit GitHub token file, or - for stdin; never uses ambient CI credentials"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-dispatch takes no positional arguments: %w", errs.ErrUsage)
			}

			request := github.HostedSmokeRequest{Repository: cmd.String("lender-repository"), RepositoryID: cmd.Int64("lender-repository-id"),
				Commit: cmd.String(flagCommit), Target: cmd.String("target"), Tag: cmd.String("tag"), CheckOnly: cmd.Bool("check-only"),
				PlanSHA256: cmd.String(flagProjectPlanSHA), WorkflowSHA256: cmd.String("workflow-sha256")}
			if err := request.Validate(); err != nil {
				return err
			}

			if err := ctx.Err(); err != nil {
				return err
			}

			token, err := clitoken.Resolve(cmd)
			if err != nil {
				return err
			}

			receipt, err := github.DispatchHostedSmoke(ctx, request, token)
			if err != nil {
				return err
			}

			if err := json.NewEncoder(cmd.Root().Writer).Encode(receipt); err != nil {
				if receipt.RunID > 0 {
					return fmt.Errorf("write receipt for run %d (request %s); reconcile this run before retrying: %w", receipt.RunID, receipt.RequestID, err)
				}

				return err
			}

			return nil
		},
	}
}
