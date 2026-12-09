// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/adapters/gpg"
	"github.com/diggsweden/forge-ci/internal/adapters/openpgp"
	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/secret"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// gpgGroup wires `forge-ci release gpg <verb>` — manages the GPG
// key lifecycle for the release flow: import a private key (with
// optional gpg-agent passphrase pre-seeding + git-signing config),
// then clean it up post-release.
func gpgGroup() *cli.Command {
	return &cli.Command{
		Name:  "gpg",
		Usage: "manage the release GPG key (import / cleanup)",
		Commands: []*cli.Command{
			gpgImportCmd(),
			gpgSignPackagesCmd(),
			gpgCleanupCmd(),
		},
	}
}

func gpgImportCmd() *cli.Command {
	return gpgImportCommand(func(ctx context.Context, cmd *cli.Command, in apprelease.GPGImportInput) error {
		return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
			_, err := apprelease.GPGImport(ctx, gpg.New(), openpgp.ReadMetadata, git.New(), d.OutputSink, in, os.Stderr)

			return err
		})
	})
}

func gpgImportCommand(importKey func(context.Context, *cli.Command, apprelease.GPGImportInput) error) *cli.Command {
	return &cli.Command{
		Name:  "import",
		Usage: "import a GPG private key, optionally cache the passphrase, optionally configure git signing",
		Description: `EXAMPLE:
   # Key and passphrase from $GPG_PRIVATE_KEY / $GPG_PASSPHRASE
   forge-ci release gpg import --git-user-signingkey --git-commit-sign`,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "git-user-signingkey", Sources: cli.EnvVars("GIT_USER_SIGNINGKEY"),
				Usage: "write user.signingkey/name/email from the imported key"},
			&cli.BoolFlag{Name: "git-commit-sign", Sources: cli.EnvVars("GIT_COMMIT_GPGSIGN"),
				Usage: "additionally write commit.gpgsign=true"},
			&cli.BoolFlag{Name: "git-config-global", Sources: cli.EnvVars("FORGE_CI_GIT_CONFIG_GLOBAL"),
				Usage: "use --global on the git config writes (env $FORGE_CI_GIT_CONFIG_GLOBAL — NOT git's reserved $GIT_CONFIG_GLOBAL, which is a path)"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			privateKey, err := secret.Resolve("", envGPGPrivateKey)
			if err != nil {
				return err
			}

			if privateKey == "" {
				return errs.CredentialRequired(errs.Credential{What: credentialGPGPrivateKey, Env: envGPGPrivateKey})
			}

			passphrase, err := secret.Resolve("", envGPGPassphrase)
			if err != nil {
				return err
			}

			return importKey(ctx, cmd, apprelease.GPGImportInput{
				PrivateKey:        privateKey,
				Passphrase:        passphrase,
				GitUserSigningKey: cmd.Bool("git-user-signingkey"),
				GitCommitGPGSign:  cmd.Bool("git-commit-sign"),
				GitConfigGlobal:   cmd.Bool("git-config-global"),
			})
		},
	}
}

func gpgSignPackagesCmd() *cli.Command {
	return &cli.Command{
		Name:  "sign-packages",
		Usage: "GPG detach-sign .deb/.rpm/.apk packages with binary .sig sidecars",
		Description: `Imports the supplied GPG private key into an ephemeral GNUPGHOME,
verifies the imported key fingerprint, signs distro packages under --dist-dir, and
then removes the temporary keyring. The private key is read from
$GPG_PRIVATE_KEY and passed to gpg via stdin; the passphrase is read from
$GPG_PASSPHRASE and passed via gpg --passphrase-fd 0.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "fingerprint", Sources: cli.EnvVars("GPG_FINGERPRINT"), Usage: "expected imported key fingerprint (required)"},
			&cli.StringFlag{Name: flagDistDir, Value: defaultDistDir, Usage: "directory containing .deb/.rpm/.apk packages"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			privateKey, err := secret.Resolve("", envGPGPrivateKey)
			if err != nil {
				return err
			}

			if privateKey == "" {
				return errs.CredentialRequired(errs.Credential{What: credentialGPGPrivateKey, Env: envGPGPrivateKey})
			}

			passphrase, err := secret.Resolve("", envGPGPassphrase)
			if err != nil {
				return err
			}

			if passphrase == "" {
				return errs.CredentialRequired(errs.Credential{What: "GPG passphrase", Env: envGPGPassphrase})
			}

			fingerprint := cmd.String("fingerprint")
			if fingerprint == "" {
				return fmt.Errorf("gpg sign-packages: the expected key fingerprint is required: pass --fingerprint or set $GPG_FINGERPRINT: %w", errs.ErrUsage)
			}

			return withEphemeralGNUPGHome(ctx, func() error {
				_, err := apprelease.GPGSignPackages(ctx, gpg.NewIsolated(), os.Stderr, apprelease.GPGSignPackagesInput{
					PrivateKey:  privateKey,
					Fingerprint: fingerprint,
					Passphrase:  passphrase,
					Dir:         cmd.String(flagDistDir),
				})

				return err
			})
		},
	}
}

func gpgCleanupCmd() *cli.Command {
	return &cli.Command{
		Name:  commandCleanup,
		Usage: "delete the imported GPG key and stop gpg-agent (idempotent; safe under if: always())",
		Description: `EXAMPLE:
   forge-ci release gpg cleanup --fingerprint 1234ABCD...`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "fingerprint", Sources: cli.EnvVars("GPG_FINGERPRINT"), Usage: "GPG key fingerprint to delete from the local keyring"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			apprelease.GPGCleanup(ctx, gpg.New(), cmd.String("fingerprint"), os.Stderr)

			return nil
		},
	}
}

// agentStopTimeout bounds the one request that stops the temporary agent.
const agentStopTimeout = 10 * time.Second

func withEphemeralGNUPGHome(ctx context.Context, fn func() error) error {
	base, err := cienv.TempRoot("")
	if err != nil {
		return err
	}

	home, err := os.MkdirTemp(base, "forge-ci-gnupg-*")
	if err != nil {
		return fmt.Errorf("create temporary GNUPGHOME under %s: %w", filepath.Clean(base), err)
	}

	if err := os.Chmod(home, 0o700); err != nil { //nolint:gosec // G302 false positive: 0o700 is the intentionally private mode gpg requires for GNUPGHOME.
		_ = os.RemoveAll(home)

		return fmt.Errorf("chmod temporary GNUPGHOME: %w", err)
	}

	restoreGNUPGHome, setErr := cienv.SetTemporarily("GNUPGHOME", home)
	if setErr != nil {
		_ = os.RemoveAll(home)

		return setErr
	}

	defer func() {
		// gpg started an agent for this home, and it holds the unlocked key
		// after gpg exits. Stop it while GNUPGHOME still names the home, and
		// also when the caller's context is already cancelled. The adapter
		// reports a failure itself; the signing result is what is returned.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentStopTimeout)
		gpg.NewIsolated().KillAgent(stop)
		cancel()

		restoreGNUPGHome()

		_ = os.RemoveAll(home)
	}()

	return fn()
}
