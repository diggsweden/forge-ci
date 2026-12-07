// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
)

func imageContextCmd() *cli.Command {
	return &cli.Command{
		Name:  "image-context",
		Usage: "stage the Linux binaries of one GoReleaser build as a release image build context",
		Description: `Copies each Linux binary of the GoReleaser build --goreleaser-build into
--output-dir as dist/linux-<arch>/<binary>-linux-<arch>, the layout build-go
writes and a Containerfile picks by TARGETARCH. GoReleaser's
<dist-dir>/artifacts.json names each binary's file, so its per-build
directory names are never guessed. A build without a Linux binary, two
binaries of one architecture and a non-empty --output-dir are refused.
Digest the context with release dist-digest --manifest-root . and hand it to
release-images as its context-artifact.

EXAMPLE:
   forge-ci release image-context --goreleaser-build app-pie --output-dir image-context`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "goreleaser-build", Required: true, Usage: "id of the GoReleaser build whose Linux binaries the image copies"},
			&cli.StringFlag{Name: flagDistDir, Value: defaultDistDir, Usage: "GoReleaser's dist directory, holding its artifacts.json"},
			&cli.StringFlag{Name: "output-dir", Required: true, Usage: "image build context to stage the binaries in; absent or empty"},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			staged, err := apprelease.StageGoReleaserImageContext(apprelease.GoReleaserImageContextInput{
				DistDir:   cmd.String(flagDistDir),
				Build:     cmd.String("goreleaser-build"),
				OutputDir: cmd.String("output-dir"),
			})
			if err != nil {
				return err
			}

			for _, path := range staged {
				_, _ = fmt.Fprintln(os.Stderr, "staged "+path)
			}

			return nil
		},
	}
}
