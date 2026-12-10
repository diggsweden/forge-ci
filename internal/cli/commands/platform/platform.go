// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package platform wires `forge-ci platform <subcmd>` — git, workspace and
// runner operations against the CI runtime (GitHub Actions / GitLab CI /
// local) the binary is executing inside: check out a repository, resolve a
// ref to a SHA, inspect the workspace, and ask a lender for an ephemeral
// runner.
package platform

import (
	"context"
	"os"

	"github.com/urfave/cli/v3"

	appplatform "github.com/diggsweden/forge-ci/internal/app/platform"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
)

// Flag names shared by the platform commands and their tests. goconst counts a
// literal across the whole package, test files included.
const (
	commandCheckout = "checkout"

	flagRef       = "ref"
	flagFetchBase = "fetch-base"
	flagSparse    = "sparse"
	flagPath      = "path"
	flagWorkspace = "workspace"
	flagOutput    = "output"
)

// New returns the `platform` subgroup command tree.
func New() *cli.Command {
	return &cli.Command{
		Name:  "platform",
		Usage: "CI-runtime git + workspace operations (check out a repo, resolve a ref, inspect the workspace, unpack a tool)",
		Commands: []*cli.Command{
			debugWorkspaceCmd(),
			checkoutCmd(),
			stagePublicKeyCmd(),
			requestRunnerCmd(),
			dependencyCmd(),
			extractArchiveCmd(),
		},
	}
}

// stagePublicKeyCmd wires `forge-ci platform stage-public-key`: copy a
// reviewed public key into the workspace for a later verification step, under
// the digest its companion file records.
//
// It stages a trust anchor; it does not establish trust. The sidecar detects
// drift inside a reviewed checkout, and which key is trusted stays the
// caller's policy, as it is for `validate signing-key`.
func stagePublicKeyCmd() *cli.Command {
	return &cli.Command{
		Name:  "stage-public-key",
		Usage: "copy a reviewed public key into the workspace at its recorded digest",
		Description: `Publishes the staged key's digest as the sha256 output.

EXAMPLE:
   forge-ci platform stage-public-key --source keys/cosign.pub      --digest-file keys/cosign.pub.sha256 --output .trust/cosign.pub`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "source", Usage: "reviewed public key file, read without following a symlink"},
			&cli.StringFlag{Name: "digest-file", Usage: "sha256sum-format sidecar recording the source key's digest"},
			&cli.StringFlag{Name: "public-key", Usage: "inline PEM public key (normalized to end in one newline; alternative to --source)"},
			&cli.StringFlag{Name: "sha256", Usage: "expected 64-hex SHA-256 of --public-key (alternative to --digest-file)"},
			&cli.StringFlag{Name: flagOutput, Required: true, Usage: "workspace-relative path to write the key to"},
			&cli.StringFlag{Name: flagWorkspace, Sources: cienv.Workspace(), Usage: "workspace root the destination is confined to (default: the working directory)"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
				return appplatform.StagePublicKey(ctx, d.OutputSink, os.Stderr, appplatform.StagePublicKeyInput{
					Source:         cmd.String("source"),
					DigestFile:     cmd.String("digest-file"),
					KeyContent:     cmd.String("public-key"),
					ExpectedSHA256: cmd.String("sha256"),
					Destination:    cmd.String(flagOutput),
					Workspace:      cmd.String(flagWorkspace),
				})
			})
		},
	}
}

func debugWorkspaceCmd() *cli.Command {
	return &cli.Command{
		Name:  "debug-workspace",
		Usage: "print workspace listing + .github-shared listing + GitHub action context",
		Description: `EXAMPLE:
   # Print the workspace + action context for debugging (takes no required flags)
   forge-ci platform debug-workspace`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "action-repository", Sources: cli.EnvVars("ACTION_REPOSITORY"), Usage: "the calling action's repository (printed in the debug block)"},
			&cli.StringFlag{Name: "action-ref", Sources: cli.EnvVars("ACTION_REF"), Usage: "the calling action's ref (printed in the debug block)"},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			return appplatform.DebugWorkspace(os.Stderr, appplatform.DebugWorkspaceInput{
				ActionRepository: cmd.String("action-repository"),
				ActionRef:        cmd.String("action-ref"),
			})
		},
	}
}
