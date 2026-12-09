// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package publish

import (
	"context"
	"os"

	"github.com/urfave/cli/v3"

	apppublish "github.com/diggsweden/forge-ci/internal/app/publish"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/secret"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func googlePlayCmd() *cli.Command {
	const envName = "GOOGLE_PLAY_SERVICE_ACCOUNT_JSON"

	return &cli.Command{
		Name:  "google-play",
		Usage: "find an AAB artifact (emitting aab-file) and validate GOOGLE_PLAY_SERVICE_ACCOUNT_JSON",
		Description: `EXAMPLE:
   forge-ci publish google-play --artifact-dir artifacts`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "artifact-dir", Value: "artifacts", Sources: cli.EnvVars("ARTIFACT_DIR"), Usage: "directory scanned for an .aab artifact"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
				annot := deps.Annotator(cmd)
				if _, err := apppublish.FindArtifact(ctx, d.OutputSink, os.Stderr, annot, apppublish.FindArtifactInput{
					Dir:       cmd.String("artifact-dir"),
					Ext:       ".aab",
					OutputKey: "aab-file",
					Label:     "AAB",
					Recursive: true,
				}); err != nil {
					return err
				}

				value, err := secret.Resolve("", envName)
				if err != nil {
					return err
				}

				if value == "" {
					annot.Errorf("add a service account JSON key with Google Play publishing permissions")

					return errs.CredentialRequired(errs.Credential{What: "Google Play service-account key", Env: envName})
				}

				return apppublish.GooglePlayCheckCredentials(ctx, os.Stderr, apppublish.GooglePlayCheckCredentialsInput{
					ServiceAccountJSON: value,
				})
			})
		},
	}
}
