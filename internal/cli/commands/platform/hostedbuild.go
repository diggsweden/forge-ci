// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/adapters/xcode"
	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const (
	usageProjectPlan    = "received JSON plan receipt"
	usageProjectPlanSHA = "authorized SHA-256 of the plan object"
	flagToolchainLock   = "toolchain-lock"
	flagCommit          = "commit"
)

func hostedBuildCmd() *cli.Command {
	return &cli.Command{
		Name: "hosted-build", Usage: "build verified Go or Rust source on an already provisioned native Mac",
		Description: "Verify the authorized plan, installed toolchain and source bundle, then run the fixed recipe and verify its binary. " +
			"Use only reviewed project source and a disposable runner with no credentials. Dependencies must already be staged. Does not sandbox source, transfer files, sign, or publish.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagProjectPlan, Required: true, Usage: usageProjectPlan},
			&cli.StringFlag{Name: flagProjectPlanSHA, Required: true, Usage: usageProjectPlanSHA},
			&cli.StringFlag{Name: "bundle", Required: true, Usage: "received source tar archive"},
			&cli.StringFlag{Name: flagToolchainLock, Required: true, Usage: "reviewed JSON toolchain lock"},
			&cli.StringFlag{Name: "workspace", Required: true, Usage: "new private build workspace"},
			&cli.StringFlag{Name: "compiler", Required: true, Usage: "absolute path to provisioned go or real rustc (with sibling Cargo)"},
			&cli.StringFlag{Name: "developer-dir", Required: true, Usage: "absolute path to the trusted Xcode Contents/Developer directory"},
			&cli.StringFlag{Name: "dependency-cache", Required: true, Usage: "absolute path to a prepared, credential-free Go module cache or Cargo home"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-build takes no positional arguments: %w", errs.ErrUsage)
			}

			call, cancel := context.WithTimeout(ctx, 15*time.Minute)
			defer cancel()

			planPath := cmd.String(flagProjectPlan)
			inputs := xcode.HostedBuildInputs{PlanSHA: cmd.String(flagProjectPlanSHA), LockPath: cmd.String(flagToolchainLock), Workspace: cmd.String("workspace"),
				Compiler: cmd.String("compiler"), DeveloperDir: cmd.String("developer-dir"), DependencyCache: cmd.String("dependency-cache")}
			probe, stop := context.WithTimeout(call, time.Minute)
			observation, err := xcode.CheckHostedMacOS(probe, planPath, inputs.PlanSHA, inputs.LockPath, inputs.Compiler, inputs.DeveloperDir)

			stop()

			if err != nil {
				return err
			}

			plan, err := git.UnpackHostedSource(call, planPath, inputs.PlanSHA, cmd.String("bundle"), inputs.LockPath, inputs.Workspace)
			if err != nil {
				return err
			}

			receipt, err := xcode.BuildVerifiedHostedSource(call, plan, inputs)
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(struct {
				Binary    string                           `json:"binary_path"`
				Toolchain build.HostedToolchainObservation `json:"toolchain"`
				Receipt   xcode.HostedBinaryReceipt        `json:"receipt"`
			}{Binary: filepath.Join(inputs.Workspace, "source", plan.Output), Toolchain: observation, Receipt: receipt})
		},
	}
}
