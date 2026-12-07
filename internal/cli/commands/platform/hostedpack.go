// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedPackCmd() *cli.Command {
	return &cli.Command{
		Name:        "hosted-pack",
		Usage:       "package a local commit for a future hosted build without uploading it",
		Description: "Export committed source into a private tar archive (maximum 64 MiB) and emit a JSON SHA-256 receipt. Uses Git archive attributes. Does not read working-tree changes, fetch missing objects, upload source, or dispatch a workflow. Submodules and symlinks are unsupported.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "repo-root", Required: true, Usage: "local source checkout root"},
			&cli.StringFlag{Name: flagCommit, Required: true, Usage: "full local source commit SHA, not a branch or tag"},
			&cli.StringFlag{Name: "out", Required: true, Usage: "new tar archive path; an existing file is never overwritten"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-pack takes no positional arguments: %w", errs.ErrUsage)
			}

			repo := &git.Repo{Dir: cmd.String("repo-root")}

			receipt, err := repo.PackSourceBundle(ctx, cmd.String(flagCommit), cmd.String("out"))
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(receipt)
		},
	}
}
