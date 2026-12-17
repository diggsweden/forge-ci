// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/cosign"
	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/cliio"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domainrelease "github.com/diggsweden/forge-ci/internal/domain/release"
)

const flagRuntimeReleaseTag = "release-tag"

func runtimePromoteVerifyFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "method", Value: "kms", Usage: "verification method: kms (public key) or sigstore (keyless OIDC)"},
		&cli.StringFlag{Name: "certificate-oidc-issuer", Usage: "expected OIDC issuer for keyless verification"},
		&cli.StringFlag{Name: "certificate-identity-regexp", Usage: "expected certificate identity regexp for keyless verification"},
		&cli.StringFlag{Name: "certificate-github-workflow-repository", Usage: "expected GitHub workflow repository (owner/repo) for GitHub OIDC verification"},
		&cli.StringFlag{Name: "alias-policy", Usage: "runtime alias policy contract (empty/forgejo/gitlab or github)"},
	}
}

func resolveRuntimePromoteIdentity(cmd *cli.Command) (bool, error) {
	method, err := domainrelease.ParseSignMethod(cmd.String("method"))
	if err != nil {
		return false, err
	}

	if method == domainrelease.SignMethodSigstore {
		return true, nil
	}

	if method != domainrelease.SignMethodKMS {
		return false, fmt.Errorf("runtime promotion requires kms or sigstore verification method: %w", errs.ErrInvalidConfig)
	}

	if !domaincontainer.ValidSHA256Hex(cmd.String("cosign-public-key-sha256")) {
		return false, fmt.Errorf("runtime promotion requires the reviewed Cosign public-key digest: %w", errs.ErrValidation)
	}

	if err := validateReleaseImagePublicKey(cmd.String("cosign-public-key-path"), cmd.String("cosign-public-key-sha256")); err != nil {
		return false, err
	}

	return false, nil
}

func runtimeImagesPromoteCmd() *cli.Command {
	flags := append(append(append(signerImageSourceFlags(), multiarchImageParamFlags()...), baseImagesPublicKeyFlags()...), multiarchImageArchsFlag(), runtimeImagesBranchFlag(),
		&cli.StringFlag{Name: flagPlan, Required: true, Usage: "shared runtime plan with independent source, candidate and repository expectations"},
		&cli.StringFlag{Name: "publication-ref", Usage: "full ref from the trusted event; required with --alias-policy (default policy: publication branch only)"},
		&cli.StringFlag{Name: flagRuntimeReleaseTag, Usage: "expected semantic release tag for a final release event only"},
		&cli.BoolFlag{Name: "weekly", Usage: "expect a scheduled weekly branch build"},
		&cli.StringFlag{Name: "channel", Usage: "expected rolling channel from publication policy"},
		&cli.StringFlag{Name: "build-stamp", Usage: "expected source timestamp suffix paired with --channel"},
		&cli.StringFlag{Name: flagTarget, Required: true, Usage: "target in the shared plan"})
	flags = append(flags, runtimePromoteVerifyFlags()...)

	return &cli.Command{
		Name: "promote", Usage: "verify native signatures and the publication branch head before promoting the exact runtime index",
		Description: "Run from the downloaded evidence directory. Supports GitHub, Forgejo and GitLab authenticated branch-head resolution and both key-based (kms) and OIDC keyless (sigstore) verification. Writes published-ref.txt only after the destination serves the signed digest. No signing key is accepted.",
		Flags:       flags,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			keyless, err := resolveRuntimePromoteIdentity(cmd)
			if err != nil {
				return err
			}

			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				source, err := dep.RequireBranchHeadResolver()
				if err != nil {
					return err
				}

				return withReleaseImageDockerConfig(cmd.String(flagAuthFile), func() error {
					ref, err := appcontainer.PromoteRuntimePublication(ctx,
						ociregistry.WithAuthFile(cmd.String(flagAuthFile)), cosign.NewIsolated("DOCKER_CONFIG"), source, os.Stderr,
						appcontainer.RuntimePublicationPromoteInput{
							PlanPath:                     cmd.String(flagPlan),
							Target:                       cmd.String(flagTarget),
							AliasPolicy:                  cmd.String("alias-policy"),
							PublicationRef:               cmd.String("publication-ref"),
							ReleaseTag:                   cmd.String(flagRuntimeReleaseTag),
							Weekly:                       cmd.Bool("weekly"),
							Channel:                      cmd.String("channel"),
							BuildStamp:                   cmd.String("build-stamp"),
							Manifest:                     runtimeManifestInput(cmd),
							PublicKey:                    cmd.String("cosign-public-key-path"),
							Keyless:                      keyless,
							CertOIDCIssuer:               cmd.String("certificate-oidc-issuer"),
							CertIdentityRegexp:           cmd.String("certificate-identity-regexp"),
							CertGitHubWorkflowRepository: cmd.String("certificate-github-workflow-repository"),
							PublicationBranch:            cmd.String("publication-branch"),
						})
					if err != nil {
						return err
					}

					if err := cliio.WriteFile("published-ref.txt", []byte(ref+"\n"), 0o600); err != nil {
						return err
					}

					_, err = fmt.Fprintln(os.Stdout, ref)

					return err
				})
			})
		},
	}
}

func runtimeImagesPromoteReleaseCmd() *cli.Command {
	base := []cli.Flag{
		&cli.StringFlag{Name: flagRoster, Value: "containers/runtime/images.json", Usage: "product-owned runtime roster JSON"},
		&cli.StringFlag{Name: flagTarget, Usage: "optional single target in the roster (empty promotes all targets)"},
		&cli.StringFlag{Name: flagPlatforms, Usage: "comma-separated linux/<arch> platforms selected at build time (default: full roster)"},
		&cli.StringFlag{Name: flagImageNamespace, Required: true, Usage: "registry/owner namespace"},
		&cli.StringFlag{Name: flagSourceSHA, Required: true, Usage: "release-request commit SHA whose runtime images were built and signed"},
		&cli.StringFlag{Name: "release-sha", Required: true, Usage: "final release tag commit SHA"},
		&cli.StringFlag{Name: flagRuntimeReleaseTag, Required: true, Usage: "final semantic release tag (e.g. v0.97.0)"},
		&cli.StringFlag{Name: "repo-dir", Value: ".", Usage: "git checkout directory used to verify metadata-only diff between source-sha and release-sha"},
		&cli.BoolFlag{Name: "skip-verify", Usage: "skip Cosign verification only when signing/transparency is explicitly disabled"},
		regflags.AuthFile(regflags.AuthFileOpts{Usage: "registry auth file for reading and tagging runtime images"}),
	}
	pubFlags := baseImagesPublicKeyFlags()
	verifyFlags := runtimePromoteVerifyFlags()
	flags := make([]cli.Flag, 0, len(base)+len(pubFlags)+len(verifyFlags))
	flags = append(flags, base...)
	flags = append(flags, pubFlags...)
	flags = append(flags, verifyFlags...)

	return &cli.Command{
		Name: "promote-release", Usage: "promote existing signed release-request runtime digests to final release tags without rebuilding",
		Description: "Proves that release-sha differs from source-sha only in release metadata (CHANGELOG.md), verifies the Cosign signature and SLSA provenance on the existing source-sha runtime image(s), and copies those exact digests to the release tag and its semver aliases.",
		Flags:       flags,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			skipVerify := cmd.Bool("skip-verify")

			var keyless bool

			if !skipVerify {
				var err error

				keyless, err = resolveRuntimePromoteIdentity(cmd)
				if err != nil {
					return err
				}
			}

			repo := git.New()
			repo.Dir = cmd.String("repo-dir")

			return withReleaseImageDockerConfig(cmd.String(flagAuthFile), func() error {
				refs, err := appcontainer.PromoteRuntimeRelease(ctx,
					ociregistry.WithAuthFile(cmd.String(flagAuthFile)), cosign.NewIsolated("DOCKER_CONFIG"), repo, os.Stderr,
					appcontainer.RuntimeReleasePromoteInput{
						RosterFile:                   cmd.String(flagRoster),
						Platforms:                    cmd.String(flagPlatforms),
						Target:                       cmd.String(flagTarget),
						Namespace:                    cmd.String(flagImageNamespace),
						SourceSHA:                    cmd.String(flagSourceSHA),
						ReleaseSHA:                   cmd.String("release-sha"),
						ReleaseTag:                   cmd.String(flagRuntimeReleaseTag),
						AliasPolicy:                  cmd.String("alias-policy"),
						SkipVerify:                   skipVerify,
						PublicKey:                    cmd.String("cosign-public-key-path"),
						Keyless:                      keyless,
						CertOIDCIssuer:               cmd.String("certificate-oidc-issuer"),
						CertIdentityRegexp:           cmd.String("certificate-identity-regexp"),
						CertGitHubWorkflowRepository: cmd.String("certificate-github-workflow-repository"),
					})
				if err != nil {
					return err
				}

				for _, ref := range refs {
					if _, err := fmt.Fprintln(os.Stdout, ref); err != nil {
						return err
					}
				}

				return nil
			})
		},
	}
}
