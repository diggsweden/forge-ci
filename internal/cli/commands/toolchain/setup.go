// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package toolchain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/mise"
	apptoolchain "github.com/diggsweden/forge-ci/internal/app/toolchain"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/planfile"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/jobuser"
)

func setupCmd() *cli.Command {
	return &cli.Command{
		Name:  "setup",
		Usage: "configure mise isolation, trust config, validate install mode, install and expose tools in one step",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagMiseRoot, Value: ".", Sources: planfile.Vars(planScopeSetup, flagMiseRoot, "MISE_PROJECT_ROOT"), Usage: usageMiseRoot},
			&cli.StringFlag{Name: "isolation", Value: "cached", Sources: planfile.Vars(planScopeSetup, "isolation", "SETUP_ISOLATION"), Usage: "isolation mode: cached or strict (strict isolates mise dirs under temp-dir)"},
			&cli.StringFlag{Name: flagLocked, Value: lockedDefault, Sources: planfile.Vars(planScopeSetup, flagLocked, "MISE_LOCKED_INSTALL"), Usage: "whether mise install runs in locked mode: true|false"},
			&cli.StringFlag{Name: flagTools, Sources: planfile.Vars(planScopeSetup, flagTools, "TOOLSET_TOOLS"), Usage: "whitespace-separated mise tool selectors (empty installs full config)"},
			&cli.BoolFlag{Name: "github-token-present", Usage: "whether MISE_GITHUB_TOKEN is set for unlocked GitHub downloads (auto-detected from MISE_GITHUB_TOKEN when unset)"},
			&cli.BoolFlag{Name: "skip-install", Usage: "skip mise tool installation (e.g. on cache hit) and only expose tools"},
			&cli.StringFlag{Name: flagPathFile, Required: true, Sources: planfile.Vars(planScopeSetup, flagPathFile, "FORGEJO_PATH", "GITHUB_PATH"), Usage: "runner path file"},
			&cli.StringFlag{Name: flagEnvFile, Required: true, Sources: planfile.Vars(planScopeSetup, flagEnvFile, "FORGEJO_ENV", "GITHUB_ENV"), Usage: "runner env file"},
			&cli.StringFlag{Name: flagTempDir, Sources: planfile.Chain(planScopeSetup, flagTempDir, cienv.TempDir()), Usage: "temporary directory for strict isolation"},
			&cli.StringFlag{Name: "mise-bin", Sources: planfile.Vars(planScopeSetup, "mise-bin", "MISE_BIN"), Usage: "mise binary path"},
			commonflags.RetryAttempts(4, "attempts for each mise install", planfile.Vars(planScopeSetup, commonflags.FlagRetryAttempts, "MISE_INSTALL_RETRY_ATTEMPTS")),
			commonflags.RetryDelay(10*time.Second, "initial retry delay", planfile.Vars(planScopeSetup, commonflags.FlagRetryDelay, "MISE_INSTALL_RETRY_DELAY")),
			&cli.IntFlag{Name: "http-timeout-seconds", Value: 120, Sources: planfile.Vars(planScopeSetup, "http-timeout-seconds", "MISE_INSTALL_HTTP_TIMEOUT_SECONDS"), Usage: "MISE_HTTP_TIMEOUT in seconds"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			cached, err := isolationToCacheBool(cmd.String("isolation"))
			if err != nil {
				return err
			}

			home, err := jobuser.CheckHome()
			if err != nil {
				return err
			}

			temp, err := cienv.TempRoot(cmd.String(flagTempDir))
			if err != nil {
				return err
			}

			binHome := filepath.Join(home, ".local", "bin")

			if err := apptoolchain.SetupMiseEnv(apptoolchain.SetupMiseEnvInput{
				Home:       home,
				BinHome:    binHome,
				Cache:      cached,
				RunnerTemp: temp,
				PathFile:   cmd.String(flagPathFile),
				EnvFile:    cmd.String(flagEnvFile),
			}); err != nil {
				return err
			}

			runner := mise.New()
			runner.Bin = resolveMiseBin(cmd.String("mise-bin"))

			if err := apptoolchain.TrustMiseConfig(ctx, runner, os.Stdout); err != nil {
				return err
			}

			githubTokenPresent := cmd.Bool("github-token-present") || os.Getenv("MISE_GITHUB_TOKEN") != ""
			if err := apptoolchain.ValidateMiseInstall(apptoolchain.ValidateMiseInstallInput{
				Root:               cmd.String(flagMiseRoot),
				Tools:              cmd.String(flagTools),
				Locked:             cmd.String(flagLocked),
				GithubTokenPresent: githubTokenPresent,
			}); err != nil {
				return err
			}

			if !cmd.Bool("skip-install") {
				if err := apptoolchain.InstallMiseTools(ctx, runner, os.Stdout, apptoolchain.InstallMiseToolsInput{
					Home:          home,
					Root:          cmd.String(flagMiseRoot),
					Locked:        cmd.String(flagLocked),
					Tools:         cmd.String(flagTools),
					RetryAttempts: cmd.Int(commonflags.FlagRetryAttempts),
					RetryDelay:    cmd.Duration(commonflags.FlagRetryDelay),
					HTTPTimeout:   time.Duration(cmd.Int("http-timeout-seconds")) * time.Second,
				}); err != nil {
					return err
				}
			}

			return apptoolchain.ExposeMiseTools(ctx, runner, os.Stdout, apptoolchain.ExposeMiseToolsInput{
				BinHome:  binHome,
				Root:     cmd.String(flagMiseRoot),
				PathFile: cmd.String(flagPathFile),
				Locked:   cmd.String(flagLocked),
			})
		},
	}
}

func isolationToCacheBool(mode string) (bool, error) {
	switch mode {
	case "cached":
		return true, nil
	case "strict":
		return false, nil
	default:
		return false, fmt.Errorf("--isolation must be 'cached' or 'strict', got %q: %w", mode, errs.ErrUsage)
	}
}
