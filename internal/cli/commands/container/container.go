// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package container wires `forge-ci container ...` subcommands.
//
// Subcommand tree:
//
//   - validate.go — `validate <artifacts|containerfile|namespace>`
//   - image.go — `image usable-digest`
//   - manifest.go — `manifest <digest|tag>`
//   - container.go (this file) — flat ops: login
//   - refhelpers.go — `ref resolve`
//   - binaries.go — `suffix-extracted-binaries`
//
// `container --help` groups these into categories (Build & sign / Image
// metadata & manifests / Release promotion / Validation / Workflow plumbing)
// so a human sees the handful of verbs they type apart from the workflow
// plumbing. Categorization is centralized in New via withCategory; command
// paths are unaffected.
package container

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/cliio"

	"github.com/urfave/cli/v3"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/cmdmeta"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/jobuser"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// flagRegistry is the shared flag name for the registry host, named once so the
// container package stays under goconst's literal budget.
const flagRegistry = "registry"

// flagDigest is the shared "digest" flag name, named once to stay under
// goconst's literal budget across the container package.
const flagDigest = "digest"

// flagFlavor is the shared "flavor" flag name (build-variant), named once to
// stay under goconst's literal budget across the container package.
const flagFlavor = "flavor"

// New returns the `container` subgroup command tree.
func New() *cli.Command {
	return &cli.Command{
		Name:  "container",
		Usage: "container-image helpers (build, sign, release promotion, name resolution, manifests, namespace policy, …)",
		Commands: slices.Concat(
			cmdmeta.WithCategory("Build & sign", setupImageBuilderCmd(), buildCmd(), imageGroup(), loginCmd(), attestCmd()),
			cmdmeta.WithCategory("Image metadata & manifests", builderIdentityCmd(), refGroup(), manifestGroup()),
			cmdmeta.WithCategory("Release promotion", ledgerGroup(), releaseImagesGroup(), snapshotImagesGroup(), baseImagesGroup(), packageRetentionCmd(), runtimeImagesCmd()),
			cmdmeta.WithCategory("Validation", validateGroup()),
			cmdmeta.WithCategory("Workflow plumbing", prepareKanikoActionCmd(), suffixBinariesCmd()),
		),
	}
}

func loginCmd() *cli.Command {
	return &cli.Command{
		Name:  "login",
		Usage: "write registry credentials to the shared OCI auth config used by docker, podman, buildah, skopeo, and cosign",
		Description: `Writes {"auths":{...}} to $REGISTRY_AUTH_FILE / $DOCKER_CONFIG/config.json /
~/.docker/config.json (first that applies). The password is read from a file or
stdin or $REGISTRY_PASSWORD — never argv — and the file is written 0600.
The registry is --registry ($CONTAINER_REGISTRY), which is required: an empty
one is refused rather than read as a default or as the host of a server URL.

EXAMPLES:
   echo "$TOKEN" | forge-ci container login --registry ghcr.io --registry-username "$GITHUB_ACTOR" --registry-password-file -
   forge-ci container login --registry forge.example --registry-username bot   # password from $REGISTRY_TOKEN / $REGISTRY_PASSWORD`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagRegistry, Sources: cli.EnvVars("CONTAINER_REGISTRY"), Usage: "registry host (e.g. ghcr.io, forge.example), or an image repository on it; required"},
			regflags.UsernameFor("registry username; empty is the --repository owner on the forge's own registry (--server-url's host) and refused on another one. The password is read from --registry-password-file or $REGISTRY_TOKEN / $REGISTRY_PASSWORD"),
			regflags.PasswordFile(),
			&cli.StringFlag{Name: flagAuthFile, Usage: "override the auth config path (default: $REGISTRY_AUTH_FILE, else $DOCKER_CONFIG/config.json, else ~/.docker/config.json)"},
			&cli.BoolFlag{Name: "create-auth-file", Sources: cli.EnvVars("REGISTRY_CREATE_AUTH_FILE"), Usage: "when --auth-file is empty, create a fresh job-local auth file under $RUNNER_TEMP"},
			&cli.BoolFlag{Name: "export-env", Sources: cli.EnvVars("REGISTRY_EXPORT_AUTH_FILE_ENV"), Usage: "append REGISTRY_AUTH_FILE=<auth-file> to --env-file; requires an explicit or created auth file"},
			&cli.StringFlag{Name: "env-file", Sources: cli.EnvVars("FORGEJO_ENV", "GITHUB_ENV"), Usage: "runner env file used with --export-env"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				registry, err := registryForLogin(cmd.String(flagRegistry))
				if err != nil {
					return err
				}

				authFile, err := authFileForLogin(cmd.String(flagAuthFile), cmd.Bool("create-auth-file"))
				if err != nil {
					return err
				}

				username, password, err := loginCredentials(cmd, registry)
				if err != nil {
					return err
				}

				loginPath, err := loginAuthPath(authFile)
				if err != nil {
					return err
				}

				if err := appcontainer.RegistryLogin(os.Stderr, appcontainer.RegistryLoginInput{
					Registry: registry,
					Username: username,
					Password: password,
					AuthFile: loginPath,
				}); err != nil {
					return err
				}

				if err := publishAuthFilePath(ctx, cmd, dep, loginPath); err != nil {
					return err
				}

				return maybeExportRegistryAuthFile(cmd.Bool("export-env"), cmd.String("env-file"), authFile)
			})
		},
	}
}

// loginCredentials reads the username and password login writes: the
// password from its file or environment, the username defaulted for the
// forge's own registry.
func loginCredentials(cmd *cli.Command, registry string) (string, string, error) {
	username := strings.TrimSpace(cmd.String(regflags.FlagUsername))

	password, err := regflags.FileOrEnv(cmd.String(regflags.FlagPasswordFile), releaseImagesDefaultEnvVar, "REGISTRY_PASSWORD")
	if err != nil {
		return "", "", err
	}

	username, password, err = registryLoginCredentials(cmd, registry, username, password)
	if err != nil {
		return "", "", err
	}

	if username, err = loginUser(username, cienv.RepositoryOf(cmd), registry, cienv.ServerURLOf(cmd)); err != nil {
		return "", "", err
	}

	if password == "" {
		return "", "", errs.CredentialRequired(errs.Credential{What: regflags.CredPassword, Flag: regflags.FlagPasswordFile, Env: releaseImagesDefaultEnvVar})
	}

	return username, password, nil
}

// loginAuthPath is the auth file login writes: the one given or created,
// else the default the runner's environment names.
func loginAuthPath(authFile string) (string, error) {
	if authFile != "" {
		return authFile, nil
	}

	return defaultRegistryAuthFile()
}

// publishAuthFilePath reports where the auth file landed, as a step output for
// later steps to pick up.
//
// It is a convenience, not the point of logging in, and that distinction decides
// how a failure is handled. GitHub and Forgejo runners always provide an output
// file, so the write never fails there. GitLab provides none unless the pipeline
// nominates one in $CI_OUTPUT — and returning that error made a *successful*
// login exit non-zero on GitLab for every pipeline that never asked for an
// output: the credential was written, the login had worked, and the job failed
// anyway.
//
// So a missing sink degrades to a notice, the way an unmet capability does
// elsewhere, and --export-env remains the explicit way to hand the path onward.
// Any other error still fails the command, because that is a real write problem
// rather than a platform difference.
func publishAuthFilePath(ctx context.Context, cmd *cli.Command, dep *deps.Deps, authFile string) error {
	err := dep.OutputSink.Set(ctx, flagAuthFile, authFile)
	if err == nil {
		return nil
	}

	if !errors.Is(err, errs.ErrUsage) {
		return err
	}

	deps.Annotator(cmd).Noticef("logged in; the %s path was not published as a step output — %v", flagAuthFile, err)

	return nil
}

// registryForLogin is the registry a login writes credentials for: the
// --registry given. There is no default and it never follows a server URL: a
// forge password written under a registry the job did not name (ghcr.io for
// a blanked $CONTAINER_REGISTRY) is a credential sent to the wrong host.
func registryForLogin(registry string) (string, error) {
	registry = strings.TrimSpace(registry)
	if registry == "" {
		return "", fmt.Errorf("container login: --registry (or $CONTAINER_REGISTRY) is required: %w", errs.ErrUsage)
	}

	// A host, a URL or an image repository on the registry all name it, as
	// they do for every other registry flag of the engine.
	host, err := domaincontainer.RegistryHost(registry)
	if err != nil {
		return "", fmt.Errorf("container login: --registry: %w", err)
	}

	return host, nil
}

// loginUser is the user of a login: the one given, else the rule every image
// verb shares (registryLoginUser): the repository owner on the forge's own
// registry, whom its tokens log in as, and refused anywhere else. Without a
// server URL nothing says which registry is the forge's, so none is.
func loginUser(username, repository, registry, serverURL string) (string, error) {
	serverHost, err := appcontainer.OptionalRegistryHost(appcontainer.NormalizedServerURL(serverURL))
	if err != nil {
		return "", err
	}

	foreign := serverHost == "" || !strings.EqualFold(registry, serverHost)

	user, err := registryLoginUser(username, repository, imageRegistry{Host: registry, Foreign: foreign}, loginUserSettings)
	if err != nil {
		return "", fmt.Errorf("container login: %w", err)
	}

	return user, nil
}

func authFileForLogin(authFile string, create bool) (string, error) {
	authFile = strings.TrimSpace(authFile)
	if authFile != "" || !create {
		return authFile, nil
	}

	tmp, err := os.CreateTemp(runnerTempDir(), "registry-auth.*.json")
	if err != nil {
		return "", fmt.Errorf("container login: create isolated auth file: %w", err)
	}

	path := tmp.Name()
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("container login: close isolated auth file %s: %w", path, err)
	}

	return path, nil
}

// defaultRegistryAuthFile resolves where credentials are written so BOTH
// docker and podman pick them up. Precedence mirrors the containers-auth /
// docker-config search order: $REGISTRY_AUTH_FILE (podman/buildah), then
// $DOCKER_CONFIG/config.json (docker), then ~/.docker/config.json, which
// podman also reads as a fallback.
func defaultRegistryAuthFile() (string, error) {
	if f := os.Getenv("REGISTRY_AUTH_FILE"); f != "" {
		return f, nil
	}

	if d := os.Getenv("DOCKER_CONFIG"); d != "" {
		return filepath.Join(d, "config.json"), nil
	}

	home, err := jobuser.Home()
	if err != nil {
		return "", fmt.Errorf("registry credentials go to REGISTRY_AUTH_FILE or DOCKER_CONFIG, both unset, or else to $HOME/.docker/config.json: %w", err)
	}

	return filepath.Join(home, ".docker", "config.json"), nil
}

func runnerTempDir() string {
	return runcontext.TempRoot(os.Getenv)
}

func maybeExportRegistryAuthFile(export bool, envFile, authFile string) error {
	if !export {
		return nil
	}

	if strings.TrimSpace(authFile) == "" {
		return fmt.Errorf("container login: --export-env requires --auth-file or --create-auth-file: %w", errs.ErrUsage)
	}

	if strings.TrimSpace(envFile) == "" {
		return fmt.Errorf("container login: --export-env requires --env-file or $FORGEJO_ENV/$GITHUB_ENV: %w", errs.ErrUsage)
	}

	if err := cliio.AppendLines(envFile, "REGISTRY_AUTH_FILE="+authFile); err != nil {
		return fmt.Errorf("container login: write REGISTRY_AUTH_FILE: %w", err)
	}

	return nil
}

// forgeRegistryCreds returns the detected forge's runner-injected registry
// username and token when a resolver exists and the login target is that
// forge's own registry; otherwise empty credentials. Resolver failures are
// returned so a broken runtime context cannot silently fall back to a less
// specific credential source.
func forgeRegistryCreds(cmd *cli.Command, registry string) (string, string, error) {
	resolver, ok := deps.RegistryAuthForDetected(cmd)
	if !ok {
		return "", "", nil
	}

	auth, err := resolver.ResolveRegistryAuth()
	if err != nil {
		return "", "", fmt.Errorf("resolve detected forge registry credentials: %w", err)
	}

	if !auth.MatchesRegistry(registry) {
		return "", "", nil
	}

	return auth.Username, auth.Token, nil
}

// registryLoginCredentials falls back to runner-injected forge credentials only
// when no explicit password was supplied and the target is that forge's own
// registry. Explicit username/password values always win.
func registryLoginCredentials(cmd *cli.Command, registry, username, password string) (string, string, error) {
	if password != "" {
		return username, password, nil
	}

	forgeUser, forgeToken, err := forgeRegistryCreds(cmd, registry)
	if err != nil || forgeToken == "" {
		return username, "", err
	}

	if username == "" {
		username = forgeUser
	}

	return username, forgeToken, nil
}
