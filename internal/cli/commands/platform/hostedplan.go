// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedPlanCmd() *cli.Command {
	return &cli.Command{
		Name:        "hosted-plan",
		Usage:       "emit a checksum-bound Go or Rust macOS build plan",
		Description: "Plan a fixed native Go or Rust recipe from reviewed inputs. Prints JSON and the plan SHA-256. Does not install toolchains, verify input files, upload source, or dispatch a job.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "recipe", Required: true, Usage: "go or rust"},
			&cli.StringFlag{Name: "target", Required: true, Usage: "darwin/arm64 or darwin/amd64"},
			&cli.StringFlag{Name: flagCommit, Required: true, Usage: "full source commit SHA"},
			&cli.StringFlag{Name: "bundle-sha256", Required: true, Usage: "SHA-256 reported by hosted-pack"},
			&cli.StringFlag{Name: "toolchain-version", Required: true, Usage: "exact Go or Rust version, major.minor.patch"},
			&cli.StringFlag{Name: "toolchain-lock-sha256", Required: true, Usage: "SHA-256 of the reviewed toolchain lock"},
			&cli.StringFlag{Name: "xcode-build", Required: true, Usage: "exact Xcode build ID expected on the runner"},
			&cli.StringFlag{Name: "macos-minimum", Required: true, Usage: "macOS deployment target, major.minor"},
			&cli.StringFlag{Name: "binary", Required: true, Usage: "output basename, or the Cargo binary target"},
			&cli.StringFlag{Name: "go-package", Usage: "Go main package; defaults to ."},
			&cli.BoolFlag{Name: "cgo", Usage: "enable cgo for the Go recipe"},
			&cli.StringFlag{Name: "expected-binary-sha256", Usage: "optional expected SHA-256 of an independently built unsigned binary"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-plan takes no positional arguments: %w", errs.ErrUsage)
			}

			if err := ctx.Err(); err != nil {
				return err
			}

			receipt, err := build.PlanHostedMacOS(build.HostedMacOSRequest{
				Recipe: cmd.String("recipe"), Target: cmd.String("target"), SourceCommit: cmd.String(flagCommit), BundleSHA256: cmd.String("bundle-sha256"),
				ToolchainVersion: cmd.String("toolchain-version"), ToolchainLockSHA256: cmd.String("toolchain-lock-sha256"),
				XcodeBuild: cmd.String("xcode-build"), MacOSMinimum: cmd.String("macos-minimum"), Binary: cmd.String("binary"),
				GoPackage: cmd.String("go-package"), CGO: cmd.Bool("cgo"), ExpectedSHA256: cmd.String("expected-binary-sha256"),
			})
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(receipt)
		},
	}
}
