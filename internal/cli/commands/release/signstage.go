// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/adapters/gpg"
	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/secret"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domainrelease "github.com/diggsweden/forge-ci/internal/domain/release"
)

func signStageCmd() *cli.Command {
	flags := append([]cli.Flag{
		&cli.StringFlag{Name: flagManifest, Sources: cli.EnvVars("RELEASE_FILES_MANIFEST"), Usage: "release file manifest path"},
		&cli.StringFlag{Name: flagDistDir, Value: "dist", Sources: cli.EnvVars("DIST_DIR"), Usage: "release dist directory"},
		&cli.StringFlag{Name: "workflow", Required: true, Usage: "workflow path recorded in SLSA provenance, e.g. gitlab/release.yml"},
		&cli.StringFlag{Name: "go-sum", Usage: "optional go.sum path for resolved Go module dependencies"},
		&cli.StringFlag{Name: "ref-name", Sources: cienv.RefName(), Usage: "release tag name"},
		&cli.StringFlag{Name: "source-sha", Usage: "release commit SHA"},
		&cli.StringFlag{Name: "started-on", Usage: "explicit RFC3339 build start timestamp"},
		&cli.StringFlag{Name: "started-on-commit", Usage: "commit SHA whose timestamp supplies provenance startedOn and GPG SOURCE_DATE_EPOCH"},
		&cli.StringFlag{Name: "profile", Value: string(apprelease.ProvenanceProfileGeneric), Usage: "provenance profile (generic or forgejo-actions)"},
		&cli.StringFlag{Name: flagOutput, Usage: "provenance statement output path (defaults to <dist-dir>/slsa-provenance.intoto.json)"},
		&cli.BoolFlag{Name: "sign-distro-packages", Usage: "GPG-sign .deb/.rpm packages in --dist-dir before provenance and file signing"},
		&cli.BoolFlag{Name: "sign-evidence", Usage: "sign the manifest evidence section with Cosign KMS (--evidence-key)"},
		&cli.StringFlag{Name: "evidence-key", Value: "env://COSIGN_KEY", Usage: "Cosign KMS key ref used when --sign-evidence is set"},
	}, signMethodFlags("release sign-stage")...)

	return &cli.Command{
		Name:  "sign-stage",
		Usage: "run the complete release signing stage in-process (optional distro package signing, SLSA provenance, file signing, optional evidence signing, and manifest finalization)",
		Flags: flags,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(dependencies *deps.Deps) error {
				return runSignStage(ctx, cmd, dependencies)
			})
		},
	}
}

func runSignStage(ctx context.Context, cmd *cli.Command, dependencies *deps.Deps) error {
	profile, err := parseProvenanceProfile(cmd.String("profile"))
	if err != nil {
		return err
	}

	provIn, err := provenanceContext(ctx, cmd, dependencies, profile)
	if err != nil {
		return err
	}

	startedOn, err := resolveStartedOn(ctx, git.New(), cmd.String("started-on"), cmd.String("started-on-commit"))
	if err != nil {
		return err
	}

	provIn.GoSum = openGoSum(cmd.String("go-sum"))
	provIn.StartedOn = startedOn

	// When GPG signing files without an explicit --source-date-epoch, derive it
	// from the resolved commit timestamp so signatures stay reproducible.
	if cmd.String("source-date-epoch") == "" && startedOn != "" {
		if ts, parseErr := time.Parse(time.RFC3339, startedOn); parseErr == nil {
			_ = cmd.Set("source-date-epoch", strconv.FormatInt(ts.Unix(), 10))
		}
	}

	if err := validateSignStageKeyIsolation(cmd.String("method"), cmd.Bool("sign-evidence"), cmd.Bool("sign-distro-packages")); err != nil {
		return err
	}

	fileSigner, err := buildSigner(ctx, cmd, os.Stderr)
	if err != nil {
		return err
	}

	stageDeps := apprelease.SignStageDeps{
		FileSigner: fileSigner,
	}

	stageIn := apprelease.SignStageInput{
		ReleaseFiles:       releaseFilesInput(cmd),
		Provenance:         provIn,
		ProvenanceOutput:   cmd.String(flagOutput),
		SignDistroPackages: cmd.Bool("sign-distro-packages"),
		GPGFingerprint:     cmd.String(flagFingerprint),
		SignEvidence:       cmd.Bool("sign-evidence"),
	}

	if err := attachSignStageEvidenceSigner(cmd, &stageDeps, stageIn); err != nil {
		return err
	}

	if !stageIn.SignDistroPackages {
		_, err = apprelease.SignStage(ctx, stageDeps, os.Stderr, stageIn)

		return err
	}

	return runSignStageWithDistroPackages(ctx, stageDeps, stageIn)
}

// validateSignStageKeyIsolation enforces the single-key-per-process invariant
// before any key material is loaded into memory.
func validateSignStageKeyIsolation(method string, signEvidence, signDistroPackages bool) error {
	isGPG := method == string(domainrelease.SignMethodGPG)

	if signEvidence && (isGPG || signDistroPackages) {
		return fmt.Errorf("sign-stage: --sign-evidence (Cosign) cannot run in the same process as GPG signing; run evidence signing in its own step: %w", errs.ErrInvalidConfig)
	}

	if signDistroPackages && !isGPG {
		return fmt.Errorf("sign-stage: --sign-distro-packages (GPG) cannot run in the same process as %s file signing; run distro package signing in its own step: %w", method, errs.ErrInvalidConfig)
	}

	return nil
}

func attachSignStageEvidenceSigner(cmd *cli.Command, stageDeps *apprelease.SignStageDeps, stageIn apprelease.SignStageInput) error {
	if !stageIn.SignEvidence {
		return nil
	}

	evidenceSigner, err := buildKMSSigner(domainrelease.SignMethodKMS, cmd.String("evidence-key"), os.Stderr)
	if err != nil {
		return err
	}

	stageDeps.EvidenceSigner = evidenceSigner

	return nil
}

func runSignStageWithDistroPackages(ctx context.Context, stageDeps apprelease.SignStageDeps, stageIn apprelease.SignStageInput) error {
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

	if stageIn.GPGFingerprint == "" {
		return fmt.Errorf("sign-stage: --fingerprint is required when --sign-distro-packages is set: %w", errs.ErrUsage)
	}

	stageIn.GPGPrivateKey = privateKey
	stageIn.GPGPassphrase = passphrase
	stageDeps.GPGPackageSigner = gpg.NewIsolated()

	return withEphemeralGNUPGHome(ctx, func() error {
		_, runErr := apprelease.SignStage(ctx, stageDeps, os.Stderr, stageIn)

		return runErr
	})
}
