// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"context"
	"os"

	"github.com/urfave/cli/v3"

	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
)

func changelogCmd() *cli.Command {
	return &cli.Command{
		Name:  "changelog",
		Usage: "validate a changelog file (the committed CHANGELOG.md or a generated one) is present, or read its content into the output sink",
		Description: "Two modes — full (--required: the file must exist; prints its line count " +
			"and a ten-line preview) and minimal (the file may be absent; emits content=<file body> " +
			"or content=\"No changes for this release\" via the OutputSink).\n\n" +
			"EXAMPLE:\n" +
			"   forge-ci validate changelog --changelog-file CHANGELOG.md --required",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "changelog-file",
				Required: true,
				Sources:  cli.EnvVars("CHANGELOG_FILE"),
				Usage:    "changelog file path",
			},
			&cli.BoolFlag{
				Name:  "required",
				Usage: "fail when the file is missing, and print a preview of it (full-changelog mode)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
				return appvalidate.Changelog(ctx, d.OutputSink, d.ManifestSink, os.Stderr, appvalidate.ChangelogInput{
					Path:     cmd.String("changelog-file"),
					Required: cmd.Bool("required"),
				})
			})
		},
	}
}
