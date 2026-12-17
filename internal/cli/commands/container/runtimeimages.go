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
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func runtimeImagesCmd() *cli.Command {
	return &cli.Command{
		Name: "runtime-images", Usage: "source-bound native runtime publication",
		Commands: []*cli.Command{
			runtimeImagesPlanCmd(),
			runtimeImagesStageCLICmd(),
			runtimeImagesBuildCmd(),
			runtimeImagesPublishCmd(),
			runtimeImagesCollectCmd(),
			runtimeImagesSignCmd(),
			runtimeImagesPromoteCmd(),
			runtimeImagesPromoteReleaseCmd(),
			runtimeImagesVerifySmokeCmd(),
			runtimeImagesVerifyCLICmd(),
		},
	}
}

func runtimeImagesVerifyCLICmd() *cli.Command {
	return &cli.Command{
		Name: "validate-cli", Usage: "validate downloaded or baked CLI bytes against the source checksum without executing them",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagArch, Required: true, Usage: "amd64 or arm64"},
			&cli.StringFlag{Name: "root", Value: ".", Usage: "repository root containing .engine/bin checksum recordings"},
			&cli.StringFlag{Name: flagFile, Usage: "downloaded CLI file (exclusive with image-ref)"},
			&cli.StringFlag{Name: flagImageRef, Usage: "digest-pinned retained runtime image (exclusive with file)"},
			regflags.AuthFile(regflags.AuthFileOpts{Usage: "registry auth file for reading --image-ref"}),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return appcontainer.VerifyRuntimeCLI(ctx, ociregistry.WithAuthFile(cmd.String(flagAuthFile)), cmd.String("root"), cmd.String(flagArch), cmd.String(flagFile), cmd.String(flagImageRef))
		},
	}
}

func runtimeImagesPlanCmd() *cli.Command {
	return &cli.Command{
		Name: "plan", Usage: "validate the complete product roster and emit native build/image matrices",
		Flags: append(runtimeImagesCommonFlags(false),
			&cli.StringFlag{Name: flagPlatforms, Usage: "comma-separated linux/<arch> platforms (alternative to --platform-matrix)"},
			&cli.StringFlag{Name: flagOutput, Usage: "write a source/run-bound shared native plan for release-images build/publish --target"},
			&cli.BoolFlag{Name: "write-only", Usage: "with --output: write runtime-plan.json without emitting workflow matrix outputs"},
			&cli.StringFlag{Name: flagTarget, Usage: "project one admitted target as JSON instead of emitting workflow matrices"},
			&cli.StringFlag{Name: flagArch, Usage: "with target: require and select one declared native architecture"},
			&cli.StringFlag{Name: "alias-policy", Usage: "runtime alias policy (empty/forgejo/gitlab or github)"},
			&cli.StringFlag{Name: "release-tag", Usage: "optional semantic release tag for release publication"},
			&cli.StringFlag{Name: "channel", Usage: "optional rolling channel tag (e.g. v0.90.0-pre)"},
			&cli.StringFlag{Name: "build-stamp", Usage: "optional UTC timestamp suffix paired with --channel"},
			&cli.BoolFlag{Name: "weekly", Usage: "mark this publication as a scheduled weekly build"}),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			in := runtimeImagesInput(cmd)
			in.PlanOutput = cmd.String(flagOutput)
			target := cmd.String(flagTarget)

			switch {
			case in.Platforms != "" && in.PlatformMatrix != "":
				return fmt.Errorf("runtime planning accepts only one of --platforms and --platform-matrix: %w", errs.ErrUsage)
			case cmd.IsSet(flagArch) && target == "":
				return fmt.Errorf("runtime architecture projection requires --target: %w", errs.ErrUsage)
			case cmd.Bool("write-only"):
				if in.PlanOutput == "" || target != "" {
					return fmt.Errorf("--write-only requires --output and cannot be combined with --target: %w", errs.ErrUsage)
				}

				return appcontainer.WriteRuntimeNativePlan(ctx, in, in.PlanOutput)
			case target != "":
				if in.PlanOutput == "-" {
					return fmt.Errorf("--target cannot share stdout with --output -: %w", errs.ErrUsage)
				}

				return appcontainer.PlanRuntimeTarget(ctx, os.Stdout, in, target, cmd.String(flagArch))
			}

			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				return appcontainer.PlanRuntimePublication(ctx, dep.OutputSink, in)
			})
		},
	}
}

func runtimeImagesCollectCmd() *cli.Command {
	return &cli.Command{
		Name: "collect", Usage: "download and validate native candidate metadata before emitting the smoke matrix",
		Flags: runtimeImagesFlags(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				downloader, err := dep.RequireRunArtifactDownloader()
				if err != nil {
					return err
				}

				return appcontainer.CollectRuntimePublication(ctx, downloader, dep.OutputSink, ".", runtimeImagesInput(cmd))
			})
		},
	}
}

func runtimeImagesCommonFlags(requirePlatformMatrix bool) []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: flagRoster, Value: "containers/runtime/images.json", Usage: "product-owned runtime roster JSON"},
		&cli.StringFlag{Name: "platform-matrix", Required: requirePlatformMatrix, Usage: "matrix-json from release-images plan --runtime-roster"},
		&cli.StringFlag{Name: flagImageNamespace, Required: true, Usage: "destination registry/owner namespace"},
		&cli.StringFlag{Name: flagSourceSHA, Required: true, Usage: "expected full product source commit"},
		&cli.StringFlag{Name: "checked-out-sha", Required: true, Usage: "observed checkout commit"},
		&cli.StringFlag{Name: "run-id", Required: true, Usage: "numeric run-attempt identity, for example 123-1"},
		&cli.StringFlag{Name: "publication-ref", Required: true, Usage: "full ref of the source being built"},
		runtimeImagesBranchFlag(),
	}
}

func runtimeImagesFlags() []cli.Flag {
	return runtimeImagesCommonFlags(true)
}

func runtimeImagesBranchFlag() cli.Flag {
	return &cli.StringFlag{Name: "publication-branch", Value: "main", Sources: cli.EnvVars("RUNTIME_PUBLICATION_BRANCH"), Usage: "protected publication branch selected by the reviewed caller"}
}

func runtimeImagesInput(cmd *cli.Command) appcontainer.RuntimePublicationInput {
	return appcontainer.RuntimePublicationInput{
		RosterFile: cmd.String(flagRoster), PlatformMatrix: cmd.String("platform-matrix"),
		Platforms: cmd.String(flagPlatforms), Namespace: cmd.String(flagImageNamespace),
		SourceSHA: cmd.String(flagSourceSHA), CheckedOutSHA: cmd.String("checked-out-sha"),
		RunID: cmd.String("run-id"), Ref: cmd.String("publication-ref"),
		PublicationBranch: cmd.String("publication-branch"),
		AliasPolicy:       cmd.String("alias-policy"), ReleaseTag: cmd.String("release-tag"),
		Channel: cmd.String("channel"), BuildStamp: cmd.String("build-stamp"),
		Weekly: cmd.Bool("weekly"),
	}
}

func runtimeManifestInput(cmd *cli.Command) appcontainer.SignerImageAssembleInput {
	return appcontainer.SignerImageAssembleInput{
		AuthFile: cmd.String(flagAuthFile), SourceSHA: cmd.String(flagSourceSHA),
		ServerURL: cienv.ServerURLOf(cmd), Repository: cienv.RepositoryOf(cmd),
		ImageRepository: cmd.String(flagImageRepository), RepositorySuffix: cmd.String("repository-suffix"),
		TagName: cmd.String("tag"),
		Name:    cmd.String(flagName), Archs: splitSignerLines(cmd.String(flagArchs)),
	}
}
