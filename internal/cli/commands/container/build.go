// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"os"
	"runtime"
	"strings"

	"github.com/urfave/cli/v3"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/planfile"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/security"
)

// planScopeBuild is the plan-file scope of `container build`: the
// $FORGE_CI_PLAN JSON object under this key feeds the build flags
// (flag > plan > env > default).
const planScopeBuild = "container build"

func buildCmd() *cli.Command {
	return &cli.Command{
		Name:  "build",
		Usage: "build a single native-platform container image with buildah or kaniko, without pushing it",
		Description: `Builds ONE native-platform image into local storage, a directory or an OCI
layout. It pushes nothing: release images are built and published by
` + "`container release-images build`" + `. In oci mode the exported layout is
scanned before it is kept; fixable findings at or above the default
blocking threshold, and unfixed CRITICAL ones .trivyignore.yaml does not
approve, stop it. Authentication uses --auth-file when supplied, otherwise
the shared config written by ` + "`container login`" + `; the layer cache is a
registry repo, read only. Every flag may also be fed from the
$FORGE_CI_PLAN plan file under the "container build" scope
(flag > plan > env > default).

MODES (--mode):
   load   build into local storage under --image-ref, for smoke tests — self-runtime
   local  export a stage's filesystem to --output-dir — binary extraction
   oci    retain a fresh OCI --output-dir for a dependent job, scanned as
          --image-ref

EXAMPLES:
   # Build into local storage for a smoke test
   forge-ci container build --mode load --image-ref app:test

   # Export a stage's files, e.g. a compiled binary
   forge-ci container build --mode local --target export-binary --output-dir dist

   # Build and scan a single platform into an OCI layout
   forge-ci container build --mode oci --output-dir layout --image-ref ghcr.io/owner/app \
     --platform linux/amd64`,
		Flags:  append(append(append(buildImageFlags(), scanFlags()...), imageBuilderFlags()...), commonflags.TrivyDBFlags()...),
		Action: runBuild,
	}
}

// runBuild builds one platform and, in oci mode, scans the exported layout.
func runBuild(ctx context.Context, cmd *cli.Command) error {
	buildInput := buildImageInputFromCmd(cmd)

	builder, err := imageBuilderFromCmd(cmd)
	if err != nil {
		return err
	}

	tempRoot, err := cienv.TempRoot("")
	if err != nil {
		return err
	}

	scanner, err := imageScanner(cmd)
	if err != nil {
		return err
	}

	return deps.FromCmd(ctx, cmd, func(*deps.Deps) error {
		return appcontainer.BuildAndScan(ctx, builder, scanner, os.Stderr, os.Stderr, deps.Annotator(cmd),
			appcontainer.BuildAndScanInput{
				Build:        buildInput,
				ScanSeverity: security.DefaultContainerBlockSeverity,
				TrivyVersion: cmd.String("trivy-version"),
				TempRoot:     tempRoot,
			})
	})
}

// scanFlags returns the in-process scan flags of `container build`.
func scanFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "trivy-version", Sources: planfile.Vars(planScopeBuild, "trivy-version", "TRIVY_VERSION"), Usage: "version embedded in the GitLab container-scanning report"},
	}
}

// buildImageFlags returns the core build flags of `container build`.
// A fresh slice each call so callers can append safely.
func buildImageFlags() []cli.Flag {
	return []cli.Flag{
		regflags.AuthFile(regflags.AuthFileOpts{PlanScope: planScopeBuild, Usage: "explicit registry auth file shared by base/cache reads and publication"}),
		&cli.StringFlag{Name: flagContext, Value: ".", Sources: planfile.Vars(planScopeBuild, "context", "BUILD_CONTEXT"), Usage: "build context directory"},
		&cli.StringFlag{Name: flagFile, Sources: planfile.Vars(planScopeBuild, "file", "CONTAINER_FILE"), Usage: "path to the Containerfile/Dockerfile"},
		&cli.StringFlag{Name: "target", Sources: planfile.Vars(planScopeBuild, "target", "BUILD_TARGET"), Usage: "multi-stage target stage to build"},
		&cli.StringFlag{Name: flagPlatform, Sources: planfile.Vars(planScopeBuild, "platform", "BUILD_PLATFORM"), Usage: "single target platform, e.g. linux/arm64; must be the host's architecture (built natively, never emulated)"},
		&cli.StringFlag{Name: "labels", Sources: planfile.Vars(planScopeBuild, "labels", "LABELS"), Usage: "newline-separated key=value OCI labels"},
		&cli.StringFlag{Name: "source-date-epoch", Sources: planfile.Vars(planScopeBuild, "source-date-epoch", "SOURCE_DATE_EPOCH"), Usage: "unix seconds; clamps image/layer timestamps for reproducible digests"},
		&cli.StringFlag{Name: flagCacheRepo, Sources: planfile.Vars(planScopeBuild, flagCacheRepo, "BUILD_CACHE_REPO"), Usage: "dedicated registry repo for the layer cache (e.g. ghcr.io/owner/buildcache). Empty disables caching. Imported best-effort, never exported."},
		&cli.StringFlag{Name: "mode", Required: true, Sources: planfile.Vars(planScopeBuild, "mode", "BUILD_MODE"), Usage: "output mode: load | local | oci (oci never exports registry cache)"},
		&cli.StringFlag{Name: flagImageRef, Sources: planfile.Vars(planScopeBuild, flagImageRef, "IMAGE_REF"), Usage: "local tag (load), or the image the oci-mode scan reports on"},
		&cli.StringFlag{Name: flagOutputDir, Sources: planfile.Vars(planScopeBuild, flagOutputDir, "OUTPUT_DIR"), Usage: "destination for local export, or a fresh directory for oci mode"},
	}
}

func buildImageInputFromCmd(cmd *cli.Command) appcontainer.BuildImageInput {
	return appcontainer.BuildImageInput{
		AuthFile:        cmd.String(regflags.FlagAuthFile),
		Context:         cmd.String(flagContext),
		Containerfile:   cmd.String(flagFile),
		Target:          cmd.String("target"),
		Platform:        cmd.String(flagPlatform),
		HostArch:        runtime.GOARCH,
		Labels:          splitLines(cmd.String("labels")),
		SourceDateEpoch: cmd.String("source-date-epoch"),
		CacheRepo:       cmd.String(flagCacheRepo),
		Mode:            domaincontainer.BuildOutputMode(cmd.String("mode")),
		ImageRef:        cmd.String("image-ref"),
		OutputDir:       cmd.String(flagOutputDir),
	}
}

// splitLines splits a multiline flag value into trimmed, non-empty lines.
// Labels are newline-separated, not comma-separated, so a value may hold a
// comma.
func splitLines(s string) []string {
	var out []string

	for line := range strings.SplitSeq(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}

	return out
}
