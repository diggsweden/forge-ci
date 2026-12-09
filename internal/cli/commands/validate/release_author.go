// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"context"

	"github.com/urfave/cli/v3"

	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
)

func releaseAuthorCmd() *cli.Command {
	return &cli.Command{
		Name:  "release-author",
		Usage: "validate the release commit identity and, when required, the SSH host key pin without printing values",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "author-name", Sources: cli.EnvVars("COMMIT_AUTHOR_NAME"), Usage: "release commit author name"},
			&cli.StringFlag{Name: "author-email", Sources: cli.EnvVars("COMMIT_AUTHOR_EMAIL"), Usage: "bare release commit author email address"},
			&cli.BoolFlag{Name: "require-ssh-host-pin", Usage: "also validate RELEASE_GIT_HOST_KEY_FINGERPRINT for an SSH push"},
			&cli.StringFlag{Name: "host-key-fingerprint", Sources: cli.EnvVars("RELEASE_GIT_HOST_KEY_FINGERPRINT"), Usage: "pinned SSH host key fingerprint"},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			return appvalidate.ReleaseAuthor(appvalidate.ReleaseAuthorInput{
				Name:              cmd.String("author-name"),
				Email:             cmd.String("author-email"),
				RequireSSHHostPin: cmd.Bool("require-ssh-host-pin"),
				HostKeyPin:        cmd.String("host-key-fingerprint"),
			})
		},
	}
}
