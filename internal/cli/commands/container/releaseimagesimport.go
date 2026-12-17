// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
)

func releaseImagesImportCmd() *cli.Command {
	return &cli.Command{
		Name:  subCmdImport,
		Usage: "copy unsigned release-image digests to a separate publication repository and write its ledger",
		Flags: append(releaseImagesCommonFlags(),
			&cli.StringFlag{Name: "destination-repository", Required: true, Usage: "exact publication image repository, without tag or digest"},
			&cli.StringFlag{Name: "source-registry-username", Usage: "separate reader for --image-repository on the same registry; requires --source-registry-password-file"},
			&cli.StringFlag{Name: "source-registry-password-file", Usage: "source reader password file; - reads stdin"},
			&cli.StringFlag{Name: "source-registry-auth-origin", Usage: "optional trusted HTTPS token service origin for same-registry import with a separate reader"},
			&cli.StringFlag{Name: flagOutput, Required: true, Usage: "new publication ledger under --dist-dir; the input ledger is preserved"},
		),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			common, err := releaseImagesCommonFromCmd(cmd)
			if err != nil {
				return err
			}

			if stageErr := requireReleaseStage(cmd.String(flagStage)); stageErr != nil {
				return stageErr
			}

			output := cmd.String(flagOutput)
			if pathErr := appcontainer.ValidateReleaseImagesPath(output, common.DistDir); pathErr != nil {
				return pathErr
			}

			if filepath.Clean(output) == filepath.Clean(common.Ledger) {
				return fmt.Errorf("release images: --output must preserve the input ledger: %w", errs.ErrUsage)
			}

			entries, _, err := common.admitLedger(cmd, true)
			if err != nil {
				return err
			}

			destination := cmd.String("destination-repository")
			if _, err := imageledger.PlanReleaseImport(entries, common.ReleaseTag, common.ExpectedImageRepository, destination); err != nil {
				return err
			}

			return withReleaseImagesDockerConfig(func(authFile string) error {
				registry, err := common.importRegistry(cmd, destination, authFile)
				if err != nil {
					return err
				}

				if err := common.login(authFile); err != nil {
					return err
				}

				imported, err := imageledger.ImportReleaseImages(ctx, registry, entries,
					common.ReleaseTag, common.ExpectedImageRepository, destination)
				if err != nil {
					return err
				}

				body, err := imageledger.Marshal(imported)
				if err != nil {
					return err
				}

				return cliio.WriteFile(output, body, 0o644)
			})
		},
	}
}

func (c releaseImagesCommon) importRegistry(cmd *cli.Command, destination, authFile string) (*ociregistry.Adapter, error) {
	if !cmd.IsSet("source-registry-username") && !cmd.IsSet("source-registry-password-file") && !cmd.IsSet("source-registry-auth-origin") {
		return ociregistry.WithAuthFile(authFile), nil
	}

	user := strings.TrimSpace(cmd.String("source-registry-username"))
	path := cmd.String("source-registry-password-file")

	if user == "" || path == "" {
		return nil, fmt.Errorf("provide a source registry username and password file: %w", errs.ErrUsage)
	}

	if err := cliio.SingleStdin(
		cliio.StdinInput{Flag: "source-registry-password-file", Path: path},
		cliio.StdinInput{Flag: flagRegistryPasswordFile, Path: c.RegistryPasswordFile},
	); err != nil {
		return nil, err
	}

	password, err := regflags.FileOrEnv(path)
	if err != nil {
		return nil, err
	}

	return ociregistry.WithImportCredentials(c.ExpectedImageRepository, destination, user, password, cmd.String("source-registry-auth-origin"), authFile)
}
