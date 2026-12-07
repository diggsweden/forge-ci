// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domainrelease "github.com/diggsweden/forge-ci/internal/domain/release"
)

func notesCmd() *cli.Command {
	return &cli.Command{
		Name:  "notes",
		Usage: "prepare release notes from an artifact or an exact changelog version section",
		Description: `EXAMPLE:
   forge-ci release notes --source-file CHANGELOG.md --target-file release-notes.md --tag v1.2.3`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "changelog-file", Usage: "extract the exact --tag section from this Keep a Changelog file; a duplicate section fails, and so does a missing one unless --stub-missing-section"},
			&cli.BoolFlag{Name: "stub-missing-section", Usage: "with --changelog-file, write the stub naming --tag when the changelog has no section for it; a duplicate section still fails"},
			&cli.StringFlag{Name: "source-file", Value: "ReleasenotesTmp", Sources: cli.EnvVars("SOURCE_FILE"), Usage: "path to the git-cliff–generated changelog used as the source body"},
			&cli.StringFlag{Name: "target-file", Value: domainrelease.DefaultReleaseNotesFile, Sources: cli.EnvVars("TARGET_FILE"), Usage: "destination path for the assembled release-notes body (\"-\" writes to stdout)"},
			&cli.StringFlag{Name: flagTag, Sources: cienv.ReleaseTag(), Usage: "release tag whose section --changelog-file extracts, or that the fallback header names when no source file is found"},
			&cli.StringFlag{Name: "release-sha", Sources: cli.EnvVars("RELEASE_SHA"), Usage: "release commit SHA used in the fallback body"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.IsSet("changelog-file") && cmd.IsSet("source-file") {
				return fmt.Errorf("release notes: --changelog-file and --source-file are separate source modes: %w", errs.ErrUsage)
			}

			if cmd.Bool("stub-missing-section") && !cmd.IsSet("changelog-file") {
				return fmt.Errorf("release notes: --stub-missing-section needs --changelog-file: %w", errs.ErrUsage)
			}

			return apprelease.PrepareNotes(ctx, os.Stderr, apprelease.PrepareNotesInput{
				SourceFile:     cmd.String("source-file"),
				ChangelogFile:  cmd.String("changelog-file"),
				TargetFile:     cmd.String("target-file"),
				ReleaseVersion: cmd.String(flagTag),
				ReleaseSHA:     cmd.String("release-sha"),

				StubMissingSection: cmd.Bool("stub-missing-section"),
			})
		},
	}
}
