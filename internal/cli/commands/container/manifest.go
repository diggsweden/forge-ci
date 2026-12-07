// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
)

// manifestGroup wires `forge-ci container manifest <verb>`: read a
// manifest's digest, or tag an existing manifest.
func manifestGroup() *cli.Command {
	return &cli.Command{
		Name:  "manifest",
		Usage: "digest and tag container manifests",
		Commands: []*cli.Command{
			manifestDigestCmd(),
			manifestTagCmd(),
		},
	}
}

func manifestTagCmd() *cli.Command {
	return &cli.Command{
		Name:  flagTag,
		Usage: "expose an immutable manifest digest at validated repository tags",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagImageRef, Required: true, Sources: cli.EnvVars("IMAGE_REF"), Usage: "immutable image@sha256:digest reference"},
			&cli.StringFlag{Name: flagTags, Required: true, Sources: cli.EnvVars("TAGS"), Usage: "newline-separated fully qualified destination tags"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return appcontainer.TagManifest(ctx, ociregistry.New(), cmd.String(flagImageRef), cmd.String(flagTags))
		},
	}
}

func manifestDigestCmd() *cli.Command {
	return &cli.Command{
		Name:  flagDigest,
		Usage: "print the registry-served raw manifest digest and optionally verify a digestfile",
		Description: `Fetches the raw manifest for --image-ref, computes its sha256 digest,
optionally verifies a Buildah --digestfile value against it, emits digest/ref
outputs, and prints the verified digest to stdout. This works for single image
manifests and multi-platform indexes alike.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagImageRef, Required: true, Sources: cli.EnvVars("IMAGE_REF", "MANIFEST_REF"), Usage: "registry image ref whose raw manifest digest should be computed"},
			&cli.StringFlag{Name: "digest-file", Sources: cli.EnvVars("MANIFEST_DIGEST_FILE"), Usage: "optional Buildah digestfile to verify against the registry digest; a named file that cannot be read or holds no digest fails the command"},
			regflags.AuthFile(regflags.AuthFileOpts{Usage: "registry auth file for registry digest verification"}),
			&cli.BoolFlag{Name: flagAnonymous, Usage: "read without credentials; do not consult auth-file, ambient logins or credential helpers"},
			commonflags.RetryAttempts(appcontainer.DefaultBuildPushRetryAttempts, "registry digest read attempts", cli.EnvVars("MANIFEST_DIGEST_RETRY_ATTEMPTS")),
			commonflags.RetryDelay(appcontainer.DefaultBuildPushRetryDelay, "base delay between registry digest read attempts", cli.EnvVars("MANIFEST_DIGEST_RETRY_DELAY")),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				registry := ociregistry.WithAuthFile(cmd.String(flagAuthFile))
				if cmd.Bool(flagAnonymous) {
					registry = ociregistry.NewAnonymous()
				}

				result, err := appcontainer.ResolvePushedManifestDigest(ctx, registry, dep.OutputSink, os.Stderr, appcontainer.PushedManifestDigestInput{
					Ref:           cmd.String(flagImageRef),
					DigestFile:    cmd.String("digest-file"),
					RetryAttempts: cmd.Int(commonflags.FlagRetryAttempts),
					RetryDelay:    cmd.Duration(commonflags.FlagRetryDelay),
				})
				if err != nil {
					return err
				}

				_, _ = fmt.Fprintln(os.Stdout, result.Digest)

				return nil
			})
		},
	}
}
