// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/hostedblob"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func hostedTransferCmd() *cli.Command {
	return &cli.Command{
		Name:        "hosted-transfer",
		Usage:       "upload or download one checksum-pinned hosted build input",
		Description: "Transfer one file using a short-lived URL for an independently approved HTTPS storage origin. Checks SHA-256 before upload or saving a download. Refuses redirects and existing download paths; never prints the URL.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "direction", Required: true, Usage: "upload (PUT) or download (GET)"},
			&cli.StringFlag{Name: "origin", Required: true, Usage: "independently approved HTTPS storage origin, without path or query"},
			&cli.StringFlag{Name: "url-file", Required: true, Usage: "owner-only file containing one short-lived signed URL for this operation"},
			&cli.StringFlag{Name: "file", Required: true, Usage: "local source file or new download path"},
			&cli.StringFlag{Name: "sha256", Required: true, Usage: "expected SHA-256 of the entire file"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-transfer takes no positional arguments: %w", errs.ErrUsage)
			}

			receipt, err := hostedblob.Transfer(ctx, hostedblob.Request{Direction: cmd.String("direction"), Origin: cmd.String("origin"),
				URLFile: cmd.String("url-file"), File: cmd.String("file"), SHA256: cmd.String("sha256")})
			if err != nil {
				return err
			}

			return json.NewEncoder(cmd.Root().Writer).Encode(receipt)
		},
	}
}
