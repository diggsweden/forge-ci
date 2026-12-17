// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"fmt"
	"os"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
)

const (
	flagStageRegistryUsername     = "stage-registry-username"
	flagStageRegistryPasswordFile = "stage-registry-password-file"
	stageRegistryUserEnv          = "STAGE_REGISTRY_USER"
	stageRegistryPasswordEnv      = "STAGE_REGISTRY_PASSWORD"
)

func releaseImagesStageFlag() cli.Flag {
	return &cli.StringFlag{
		Name:    flagStage,
		Value:   imageledger.ReleaseStageName,
		Sources: cli.EnvVars("PROMOTE_STAGE"),
		Usage:   "promotion stage: 'release' promotes each image to its final and moving tags; another ASCII alphanumeric token (at most 63 characters, no punctuation) such as 'dev' retains immutable finals and moves <repository>:stage-<stage><image-suffix>, with a journal of its own. --tag must match the release prefix. sign takes 'release' only",
	}
}

func releaseImagesStageFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "stage-registry", Usage: "optional expected destination registry hostname; must match the stage repository"},
		&cli.StringFlag{Name: flagStageRepo, Usage: stageRepoUsage + "; for a named stage only, defaulting to $" + stageRepoEnv},
		&cli.StringFlag{Name: flagStageRegistryUsername, Usage: "destination user for a named stage; defaults to $" + stageRegistryUserEnv + " on another registry. On the same registry give both stage credential flags for separate project logins"},
		&cli.StringFlag{Name: flagStageRegistryPasswordFile, Usage: "file holding the named stage's destination token (\"-\" reads stdin); defaults to $" + stageRegistryPasswordEnv + " on another registry"},
	}
}

// releaseImagesStage is the stage promote, rollback and cleanup act on and
// the repository it puts the release images in.
type releaseImagesStage struct {
	imageledger.Stage

	Repository string
	Host       string
	// OtherRegistry says Host is not the release images' registry, so it is
	// logged in to with credentials of its own and deletes its own tags.
	OtherRegistry bool
	Username      string
	PasswordFile  string
}

func releaseImagesStageFromCmd(cmd *cli.Command, common releaseImagesCommon) (releaseImagesStage, error) {
	if err := common.singleStdin(cmd); err != nil {
		return releaseImagesStage{}, err
	}

	target := imageledger.Stage{Name: cmd.String(flagStage), TargetRepo: strings.TrimSpace(cmd.String(flagStageRepo))}
	if target.Name == "" {
		return releaseImagesStage{}, fmt.Errorf("release images: --stage must be a nonempty ASCII alphanumeric token: %w", errs.ErrUsage)
	}

	// The release reads no stage variable; a named stage defaults to them.
	if !target.IsRelease() && target.TargetRepo == "" {
		target.TargetRepo = strings.TrimSpace(os.Getenv(stageRepoEnv))
	}

	if err := target.Validate(); err != nil {
		return releaseImagesStage{}, err
	}

	stage := releaseImagesStage{
		Stage:        target,
		Username:     strings.TrimSpace(cmd.String(flagStageRegistryUsername)),
		PasswordFile: cmd.String(flagStageRegistryPasswordFile),
	}
	if !stage.IsRelease() {
		return resolveNamedStage(cmd, common, stage)
	}

	// The ledger, provenance and release notes name the build repository, so
	// the release's final and moving tags stay there. Only the flags are
	// refused: a workflow may set the stage registry's variables once for its
	// named-stage jobs, and the release never reads them.
	if stage.TargetRepo != "" || stage.Username != "" || stage.PasswordFile != "" || cmd.String("stage-registry") != "" {
		return releaseImagesStage{}, fmt.Errorf("release images: the release stage stays in the build repository: --stage-repo, --%s and --%s are for a named stage; use an alphanumeric stage such as production for another destination: %w", flagStageRegistryUsername, flagStageRegistryPasswordFile, errs.ErrUsage)
	}

	stage.Repository = common.ExpectedImageRepository

	return stage, nil
}

func resolveNamedStage(cmd *cli.Command, common releaseImagesCommon, stage releaseImagesStage) (releaseImagesStage, error) {
	stage.Repository = stage.DestinationRepository(common.ExpectedImageRepository)

	host, err := appcontainer.RegistryHost(stage.Repository)
	if err != nil {
		return releaseImagesStage{}, err
	}

	if expected := cmd.String("stage-registry"); expected != "" && !strings.EqualFold(expected, host) {
		return releaseImagesStage{}, fmt.Errorf("stage registry %q differs from destination %q: %w", expected, host, errs.ErrValidation)
	}

	stage.Host = host
	stage.OtherRegistry = !strings.EqualFold(host, common.Registry)

	if stage.OtherRegistry && stage.Username == "" {
		stage.Username = strings.TrimSpace(os.Getenv(stageRegistryUserEnv))
	}

	explicit := cmd.IsSet(flagStageRegistryUsername) || cmd.IsSet(flagStageRegistryPasswordFile)
	if !stage.OtherRegistry && explicit && (stage.TargetRepo == "" || stage.Username == "" || stage.PasswordFile == "") {
		return releaseImagesStage{}, fmt.Errorf("separate same-registry credentials require --stage-repo, --%s and --%s: %w", flagStageRegistryUsername, flagStageRegistryPasswordFile, errs.ErrUsage)
	}

	return stage, nil
}

// Docker config keys logins by host. For two grants on one host, keep only
// the stage writer there and bind the reader to the exact source repository.
func (s releaseImagesStage) registry(common releaseImagesCommon, authFile string) (*ociregistry.Adapter, error) {
	if !s.OtherRegistry && s.Username != "" {
		user, err := common.loginUser()
		if err != nil {
			return nil, err
		}

		password, err := regflags.LoginPassword(user, common.RegistryPasswordFile)
		if err != nil {
			return nil, err
		}

		origin := common.ServerURL
		if common.Foreign {
			origin = ""
		}

		reg, err := ociregistry.WithImportCredentials(common.ExpectedImageRepository, s.Repository, user, password, origin, authFile)
		if err != nil {
			return nil, err
		}

		return reg, s.login(authFile)
	}

	if err := common.login(authFile); err != nil {
		return nil, err
	}

	return ociregistry.WithAuthFile(authFile), s.login(authFile)
}

func (s releaseImagesStage) login(authFile string) error {
	if !s.OtherRegistry && s.Username == "" {
		return nil
	}

	if s.Username == "" {
		return errs.CredentialRequired(errs.Credential{What: "destination registry user", Flag: flagStageRegistryUsername, Env: stageRegistryUserEnv})
	}

	password, err := regflags.FileOrEnv(s.PasswordFile, stageRegistryPasswordEnv)
	if err != nil {
		return err
	}

	if password == "" {
		return errs.CredentialRequired(errs.Credential{What: "destination registry token", Flag: flagStageRegistryPasswordFile, Env: stageRegistryPasswordEnv})
	}

	return appcontainer.RegistryLogin(os.Stderr, appcontainer.RegistryLoginInput{
		Registry: s.Host,
		Username: s.Username,
		Password: password,
		AuthFile: authFile,
	})
}

// tagDeleter deletes the tags the stage promoted: through the release
// images' own deleter on their registry, and through the destination
// registry's on another one.
func (s releaseImagesStage) tagDeleter(cmd *cli.Command, common releaseImagesCommon, authFile string) (imageledger.TagDeleter, error) {
	if s.OtherRegistry || (common.Foreign && s.Username != "") {
		oci := ociregistry.WithAuthFile(authFile)
		if cmd.Bool(flagTagScopedDeletion) {
			oci = oci.WithTagScopedDeletion()
		}

		return externalTagDeleter(s.Host, s.Username, "", oci)
	}

	return releaseImagesTagDeleter(cmd, common, authFile)
}

// requireJournalStage refuses a journal another stage wrote, before any tag
// is touched.
func requireJournalStage(records []imageledger.PromotionRecord, stage string) error {
	for idx, record := range records {
		if record.StageName() != stage {
			return fmt.Errorf("release images: promotion journal entry %d is for stage %q, not %q: %w", idx, record.StageName(), stage, errs.ErrValidation)
		}
	}

	return nil
}
