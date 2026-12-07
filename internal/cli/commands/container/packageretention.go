// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/dryrun"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

const (
	flagRetentionRepository = "image-repository"
	flagKeepTags            = "keep-tags"
	flagRecentCount         = "recent-count"
	flagPackagesTokenFile   = "token-file"
	flagKeepDigest          = "keep-digest"
	flagProtectedPackages   = "packages-json"

	// defaultKeepTags keeps release and pre-release tags such as v1.2.3,
	// v1.2, v1 and v1.0.0-rc.1, and a rolling tag such as v0.90.0-pre; a
	// stamped tag such as v0.90.0-pre-20261015 is left to recency.
	defaultKeepTags = `^v[0-9]+(\.[0-9]+){0,2}(-[0-9A-Za-z.]+)?$`
	// recentTags are the source-SHA tags of which the newest --recent-count
	// versions are kept.
	recentTags = `^sha-[0-9a-f]+$`
)

func packageRetentionCmd() *cli.Command {
	return &cli.Command{
		Name:  "package-retention",
		Usage: "delete GHCR package versions that no kept tag needs",
		Description: `Retention for container packages on GHCR, which deletes nothing through
the registry API: versions are removed through the GitHub Packages API, and a
version is one manifest with all its tags.

A version is kept when it holds a --keep-tags tag, when it is one of the newest
--recent-count versions holding a sha-<hex> tag, or when a kept version
lists it (an index's platform manifests) or it refers to a kept version (a
Cosign signature, attestation or SBOM tag, or an OCI referrers index). The rest
is deleted, untagged leftovers of interrupted pushes included. A manifest that
cannot be read stops the pass.

--keep-digest protects an exact consumer pin and its manifest/signature closure,
even if its tag is old or absent. It requires exactly one --image-repository. A
protected digest missing from the complete package inventory refuses the pass.

--packages-json accepts {"include":[{"repository":"ghcr.io/owner/name","digest":"sha256:..."}]}.
It groups all protected pins by repository before inventory work, preserving
their union in one pass per package. It cannot be mixed with image-repository or
keep-digest selectors. All declarations are validated before credentials.

The token is --token-file, else $GH_TOKEN, else on a GitHub runner its
$GITHUB_TOKEN with packages: write for packages linked to the repository. A
classic token with read:packages and delete:packages reaches any package of
the owner. On another forge's runner $GITHUB_TOKEN is that forge's own token
and is not read: set $GH_TOKEN.

--dry-run is the default: run it, read the list, then pass --dry-run=false.

EXAMPLE:
   forge-ci container package-retention \
     --image-repository ghcr.io/example-org/forge-ci-runtime --recent-count 10`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagProtectedPackages, Usage: "protected inventory JSON with include rows of repository/digest; all pins for each package are kept together; exclusive with image-repository and keep-digest"},
			&cli.StringSliceFlag{Name: flagKeepDigest, Usage: "consumer-pinned sha256 digest to preserve regardless of tag age; repeatable with one --image-repository"},
			&cli.StringSliceFlag{Name: flagRetentionRepository, Usage: "package to prune, as ghcr.io/<owner>/<name>; repeatable"},
			&cli.StringFlag{Name: flagKeepTags, Value: defaultKeepTags, Sources: cli.EnvVars("PACKAGE_RETENTION_KEEP_TAGS"), Usage: "regular expression of tags kept whatever their age"},
			&cli.IntFlag{Name: flagRecentCount, Value: 10, Sources: cli.EnvVars("PACKAGE_RETENTION_RECENT_COUNT"), Usage: "how many of the newest sha-<hex> tagged versions to keep (0 keeps none by recency)"},
			&cli.IntFlag{Name: flagMaxDelete, Value: 100, Sources: cli.EnvVars("PACKAGE_RETENTION_MAX_DELETE"), Usage: "refuse a package that would lose more versions than this (0 disables the bound)"},
			dryrun.DeletionFlag("PACKAGE_RETENTION_DRY_RUN"),
			&cli.StringFlag{Name: flagPackagesTokenFile, Usage: "file holding the GitHub token (default: $GH_TOKEN, then a GitHub runner's $GITHUB_TOKEN)"},
			regflags.UsernameFor("the user the token logs in to ghcr.io as, to read manifests"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			rule, err := retentionRuleFromCmd(cmd)
			if err != nil {
				return err
			}

			username := strings.TrimSpace(cmd.String(regflags.FlagUsername))
			if username == "" {
				return fmt.Errorf("package retention: name the user the token logs in to ghcr.io as with --%s or $%s: %w",
					regflags.FlagUsername, regflags.EnvUser, errs.ErrUsage)
			}

			token, err := regflags.FileOrEnv(cmd.String(flagPackagesTokenFile), packageRetentionTokenEnv(os.Getenv)...)
			if err != nil {
				return err
			}

			if strings.TrimSpace(token) == "" {
				return errs.CredentialRequired(errs.Credential{What: "GitHub Packages token", Flag: flagPackagesTokenFile, Env: "GH_TOKEN"})
			}

			packages, err := github.NewPackages(nil, token)
			if err != nil {
				return err
			}

			repositories, protected, err := retentionTargets(cmd)
			if err != nil {
				return err
			}

			return withBaseImagesDockerConfig(func(authFile string) error {
				if err := appcontainer.RegistryLogin(os.Stderr, appcontainer.RegistryLoginInput{
					Registry: github.GHCRHost, Username: cmd.String(regflags.FlagUsername), Password: token, AuthFile: authFile,
				}); err != nil {
					return err
				}

				manifests := ociregistry.WithAuthFile(authFile)

				for _, repository := range repositories {
					packageRule := rule
					if pins, found := protected[repository]; found {
						packageRule.KeepDigests = pins
					}

					if _, err := appcontainer.ApplyPackageRetention(ctx, packages, manifests, os.Stdout, appcontainer.PackageRetentionInput{
						Repository: repository,
						Rule:       packageRule,
						MaxDelete:  cmd.Int(flagMaxDelete),
						DryRun:     dryrun.Enabled(cmd),
					}); err != nil {
						return err
					}
				}

				return nil
			})
		},
	}
}

func retentionRuleFromCmd(cmd *cli.Command) (domaincontainer.RetentionRule, error) {
	if len(cmd.StringSlice(flagKeepDigest)) != 0 && len(cmd.StringSlice(flagRetentionRepository)) != 1 {
		return domaincontainer.RetentionRule{}, fmt.Errorf("package retention: --keep-digest requires exactly one --image-repository: %w", errs.ErrUsage)
	}

	rule := domaincontainer.RetentionRule{RecentCount: cmd.Int(flagRecentCount), KeepDigests: cmd.StringSlice(flagKeepDigest)}
	if raw := cmd.String(flagProtectedPackages); raw != "" {
		if len(cmd.StringSlice(flagRetentionRepository)) != 0 || len(rule.KeepDigests) != 0 {
			return rule, fmt.Errorf("packages-json is exclusive with image-repository and keep-digest: %w", errs.ErrUsage)
		}

		groups, err := domaincontainer.ParsePackageRetentionPins(raw)
		if err != nil {
			return rule, err
		}

		// This validates pin-only rules too. Each package receives its own union
		// before ApplyPackageRetention; no pin is borrowed across repositories.
		rule.KeepDigests = groups[0].Digests
	}

	if pattern := strings.TrimSpace(cmd.String(flagKeepTags)); pattern != "" {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return rule, fmt.Errorf("package retention: --%s: %w: %w", flagKeepTags, err, errs.ErrUsage)
		}

		rule.Keep = compiled
	}

	if rule.RecentCount != 0 {
		rule.Recent = regexp.MustCompile(recentTags)
	}

	return rule, rule.Validate()
}

// retentionTargets names the packages one pass prunes and the digests each
// keeps: the protected-inventory rows when given, the selected repositories
// otherwise.
func retentionTargets(cmd *cli.Command) ([]string, map[string][]string, error) {
	protected := make(map[string][]string)

	raw := cmd.String(flagProtectedPackages)
	if raw == "" {
		repositories, err := retentionRepositories(cmd)

		return repositories, protected, err
	}

	groups, err := domaincontainer.ParsePackageRetentionPins(raw)
	if err != nil {
		return nil, nil, err
	}

	repositories := make([]string, 0, len(groups))
	for _, group := range groups {
		repositories = append(repositories, group.Repository)
		protected[group.Repository] = group.Digests
	}

	return repositories, protected, nil
}

func retentionRepositories(cmd *cli.Command) ([]string, error) {
	repositories := cmd.StringSlice(flagRetentionRepository)
	if len(repositories) == 0 {
		return nil, fmt.Errorf("package retention: name --%s: %w", flagRetentionRepository, errs.ErrUsage)
	}

	for _, repository := range repositories {
		if _, _, err := ghcrOwnerAndName(repository); err != nil {
			return nil, err
		}
	}

	return repositories, nil
}

func ghcrOwnerAndName(repository string) (string, string, error) {
	host, path, _ := strings.Cut(strings.TrimSpace(repository), "/")
	owner, name, _ := strings.Cut(path, "/")

	if host != github.GHCRHost || owner == "" || name == "" {
		return "", "", fmt.Errorf("package retention: %q is not %s/<owner>/<name>; only GHCR is managed through the GitHub Packages API: %w",
			repository, github.GHCRHost, errs.ErrUsage)
	}

	return owner, name, nil
}

// packageRetentionTokenEnv names the variables the GitHub token is read from:
// $GH_TOKEN, then $GITHUB_TOKEN unless that is another server's runner token.
// A Forgejo runner injects its own job token as $GITHUB_TOKEN, which must not
// go to github.com when the configured secret is empty.
func packageRetentionTokenEnv(env func(string) string) []string {
	names := []string{"GH_TOKEN"}
	if !slices.Contains(runcontext.Token().WithheldFrom(github.PublicServerURL, env), "GITHUB_TOKEN") {
		names = append(names, "GITHUB_TOKEN")
	}

	return names
}
