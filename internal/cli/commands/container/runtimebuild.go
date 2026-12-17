// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	appartifact "github.com/diggsweden/forge-ci/internal/app/artifact"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
)

const (
	runtimeLayoutsDir    = ".forge-ci/runtime-layouts"
	runtimeEvidenceDir   = "evidence"
	runtimeRetentionDays = 30
)

func runtimeImagesStageCLICmd() *cli.Command {
	return &cli.Command{
		Name:  "stage-cli",
		Usage: "validate a built CLI binary against its recorded checksum and stage it for image builds",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagArch, Required: true, Usage: "amd64 or arm64"},
			&cli.StringFlag{Name: "root", Value: ".", Usage: "repository root containing .engine/bin checksum recordings"},
			&cli.StringFlag{Name: flagFile, Usage: "built CLI binary path (default: runtime-cli/forge-ci-<arch>)"},
			&cli.StringFlag{Name: "dest", Value: "cli-prebuilt/forge-ci", Usage: "destination path for the staged executable"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			arch := cmd.String(flagArch)

			src := cmd.String(flagFile)
			if src == "" {
				src = filepath.Join("runtime-cli", "forge-ci-"+arch)
			}

			if err := appcontainer.VerifyRuntimeCLI(ctx, nil, cmd.String("root"), arch, src, ""); err != nil {
				return err
			}

			return stageExecutableFile(src, cmd.String("dest"))
		},
	}
}

func runtimeImagesBuildCmd() *cli.Command {
	flags := append(runtimeImagesFlags(),
		&cli.StringFlag{Name: flagTarget, Required: true, Usage: "runtime target from the roster to build"},
		&cli.StringFlag{Name: flagArch, Required: true, Usage: "target architecture: amd64 or arm64"},
		&cli.StringFlag{Name: flagCacheRepo, Sources: cli.EnvVars("BUILD_CACHE_REPO"), Usage: "optional anonymous-readable registry layer cache"},
		&cli.StringFlag{Name: flagCreated, Usage: "RFC3339 creation timestamp (default: commit timestamp of --source-sha)"},
		&cli.BoolFlag{Name: "upload-artifact", Value: true, Usage: "upload staged layouts as runtime-layouts-<target>-<arch>"},
	)

	return &cli.Command{
		Name:   subCmdBuild,
		Usage:  "plan, build and stage one native runtime target layout and upload it as a run artifact",
		Flags:  append(flags, imageBuilderFlags()...),
		Action: runRuntimeImagesBuild,
	}
}

func runtimeImagesPublishCmd() *cli.Command {
	flags := append(runtimeImagesFlags(),
		&cli.StringFlag{Name: flagTarget, Required: true, Usage: "runtime target from the roster to assemble and publish"},
		regflags.AuthFile(regflags.AuthFileOpts{Usage: "registry auth file for publishing the candidate"}),
		&cli.StringFlag{Name: "temp-dir", Sources: cienv.TempDir(), Usage: "existing directory for evidence upload readback verification"},
	)

	return &cli.Command{
		Name:   "publish",
		Usage:  "download staged native layouts, scan, publish one runtime target and upload verified evidence",
		Flags:  append(flags, commonflags.TrivyDBFlags()...),
		Action: runRuntimeImagesPublish,
	}
}

func runRuntimeImagesBuild(ctx context.Context, cmd *cli.Command) error {
	in := runtimeImagesInput(cmd)
	target := cmd.String(flagTarget)
	arch := cmd.String(flagArch)

	workDir, err := os.MkdirTemp("", "forge-ci-runtime-*")
	if err != nil {
		return fmt.Errorf("create runtime work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	planPath := filepath.Join(workDir, "runtime-plan.json")
	if err := appcontainer.WriteRuntimeNativePlan(ctx, in, planPath); err != nil {
		return err
	}

	proj, err := appcontainer.ResolveRuntimeTarget(ctx, in, target, arch)
	if err != nil {
		return err
	}

	tag := strings.TrimPrefix(proj.Tag, "staging-")

	plan, err := readRuntimeTargetPlan(planPath, target, proj.Repository, tag, in.SourceSHA)
	if err != nil {
		return err
	}

	created := cmd.String(flagCreated)
	if created == "" {
		created, err = git.New().CommitTimestamp(ctx, in.SourceSHA)
		if err != nil {
			return err
		}
	}

	if err := os.RemoveAll(runtimeLayoutsDir); err != nil {
		return fmt.Errorf("clear runtime layouts directory: %w", err)
	}

	if cmd.Bool("upload-artifact") {
		defer func() { _ = os.RemoveAll(runtimeLayoutsDir) }()
	}

	if err := executeNativeImagesBuild(ctx, cmd, plan, nativeBuildOptions{
		Arch:          arch,
		Tag:           tag,
		ReleaseSHA:    in.SourceSHA,
		Created:       created,
		SourceDir:     ".",
		MetadataDir:   runtimeLayoutsDir,
		BinariesDir:   "binaries",
		CacheRepo:     cmd.String(flagCacheRepo),
		RetryAttempts: appcontainer.DefaultSignerImageAttempts,
	}); err != nil {
		return err
	}

	if !cmd.Bool("upload-artifact") {
		return nil
	}

	return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
		up, upErr := dep.RequireRunArtifactUploader()
		if upErr != nil {
			return upErr
		}

		_, upErr = appartifact.Upload(ctx, up, dep.OutputSink, os.Stderr, provider.RunArtifactUpload{
			Name:          fmt.Sprintf("runtime-layouts-%s-%s", target, arch),
			Dir:           runtimeLayoutsDir,
			RetentionDays: 1,
			IfNoFiles:     provider.IfNoFilesError,
		})

		return upErr
	})
}

func runRuntimeImagesPublish(ctx context.Context, cmd *cli.Command) error {
	if cmd.String(flagAuthFile) == "" {
		return fmt.Errorf("--%s is required: %w", flagAuthFile, errs.ErrMissingInput)
	}

	scanner, err := imageScanner(cmd)
	if err != nil {
		return err
	}

	in := runtimeImagesInput(cmd)
	target := cmd.String(flagTarget)

	workDir, err := os.MkdirTemp("", "forge-ci-runtime-*")
	if err != nil {
		return fmt.Errorf("create runtime work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	planPath := filepath.Join(workDir, "runtime-plan.json")
	if err := appcontainer.WriteRuntimeNativePlan(ctx, in, planPath); err != nil {
		return err
	}

	proj, err := appcontainer.ResolveRuntimeTarget(ctx, in, target, "")
	if err != nil {
		return err
	}

	tag := strings.TrimPrefix(proj.Tag, "staging-")

	plan, err := readRuntimeTargetPlan(planPath, target, proj.Repository, tag, in.SourceSHA)
	if err != nil {
		return err
	}

	return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
		return publishRuntimeTarget(ctx, cmd, dep, in, target, proj, tag, planPath, plan, scanner)
	})
}

func publishRuntimeTarget(
	ctx context.Context,
	cmd *cli.Command,
	dep *deps.Deps,
	in appcontainer.RuntimePublicationInput,
	target string,
	proj appcontainer.RuntimeTargetProjection,
	tag, planPath string,
	plan pipeline.ReleaseImagesPlan,
	scanner *trivy.Adapter,
) error {
	dl, err := dep.RequireRunArtifactDownloader()
	if err != nil {
		return err
	}

	up, err := dep.RequireRunArtifactUploader()
	if err != nil {
		return err
	}

	rawSources := make([]string, 0, len(proj.Archs))
	for _, arch := range proj.Archs {
		dir := "layouts-" + arch
		if _, dlErr := appartifact.Download(ctx, dl, dep.OutputSink, os.Stderr, provider.RunArtifactDownload{
			Name:       fmt.Sprintf("runtime-layouts-%s-%s", target, arch),
			Dir:        dir,
			Repository: cienv.RepositoryOf(cmd),
		}); dlErr != nil {
			return dlErr
		}

		rawSources = append(rawSources, arch+"="+dir)
	}

	sources, err := appcontainer.ParseReleaseImageLayoutSources(rawSources)
	if err != nil {
		return err
	}

	tempDir := cmd.String("temp-dir")
	if pubErr := executeReleaseImagesPublish(ctx, cmd, dep, plan, nativePublishOptions{
		LayoutSources:       sources,
		OutputDir:           runtimeEvidenceDir,
		ImageRepository:     proj.Repository,
		AuthFile:            cmd.String(flagAuthFile),
		ReleaseTag:          tag,
		ReleaseSHA:          in.SourceSHA,
		RetryAttempts:       appcontainer.DefaultSignerImageAttempts,
		PrepublicationSBOMs: true,
	}, scanner); pubErr != nil {
		if _, scanErr := appartifact.UploadVerified(ctx, up, dl, dep.OutputSink, os.Stderr, provider.RunArtifactUpload{
			Name:          "runtime-scan-" + target,
			Dir:           runtimeEvidenceDir,
			RetentionDays: runtimeRetentionDays,
			IfNoFiles:     provider.IfNoFilesError,
		}, tempDir); scanErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "runtime-images: the reports of the refused scan were not uploaded\n")
		}

		return pubErr
	}

	if err := copyRegularFile(planPath, filepath.Join(runtimeEvidenceDir, "runtime-plan.json"), 0o644); err != nil {
		return err
	}

	if _, err := appartifact.UploadVerified(ctx, up, dl, dep.OutputSink, os.Stderr, provider.RunArtifactUpload{
		Name:          "runtime-evidence-" + target,
		Dir:           runtimeEvidenceDir,
		RetentionDays: runtimeRetentionDays,
		IfNoFiles:     provider.IfNoFilesError,
	}, tempDir); err != nil {
		return err
	}

	cleanupRuntimeLayoutArtifacts(ctx, cmd, dep, target, proj.Archs)

	return nil
}

func readRuntimeTargetPlan(planPath, target, imageRepo, tag, releaseSHA string) (pipeline.ReleaseImagesPlan, error) {
	body, err := cliio.ReadRegularFile(planPath)
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, err
	}

	plan, err := pipeline.ReadRuntimeImagesPlan(body, target, imageRepo, tag, releaseSHA)
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, err
	}

	return plan, appcontainer.ValidateNativeReleaseImagesPlan(plan)
}

func cleanupRuntimeLayoutArtifacts(ctx context.Context, cmd *cli.Command, dep *deps.Deps, target string, archs []string) {
	del, err := dep.RequireRunArtifactDeleter()
	if err != nil {
		return
	}

	repo := cienv.RepositoryOf(cmd)

	for _, arch := range archs {
		name := fmt.Sprintf("runtime-layouts-%s-%s", target, arch)
		if _, delErr := appartifact.Delete(ctx, del, os.Stderr, provider.RunArtifactDelete{
			Name:          name,
			Repository:    repo,
			IgnoreMissing: true,
		}); delErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "runtime-images: warning: could not delete intermediate artifact %s\n", name)
		}
	}
}

func stageExecutableFile(src, dest string) error {
	return copyRegularFile(src, dest, 0o755)
}

func copyRegularFile(src, dest string, mode os.FileMode) error {
	data, err := cliio.ReadRegularFile(src)
	if err != nil {
		return err
	}

	// This is always a filesystem destination, even for a file named "-".
	cleanDest, err := filepath.Abs(dest)
	if err != nil {
		return fmt.Errorf("resolve destination %s: %w", dest, err)
	}

	if err := os.MkdirAll(filepath.Dir(cleanDest), 0o750); err != nil {
		return fmt.Errorf("create destination directory for %s: %w", cleanDest, err)
	}

	if err := cliio.WriteFile(cleanDest, data, mode); err != nil {
		return fmt.Errorf("write %s: %w", cleanDest, err)
	}

	return nil
}
