// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"context"
	"os"
	"path/filepath"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/xcode"
	appbuild "github.com/diggsweden/forge-ci/internal/app/build"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/secret"
	"github.com/diggsweden/forge-ci/internal/jobuser"
)

// xcodeIOSRunCmd runs the build-logic core of the iOS release build in one step
// (the xcode sibling of `build go run`). macOS-only; the host setup
// (xcode-select/brew/xcodegen) stays in the forge YAML.
// xcodeIOSRunCmd takes its two external ports rather than constructing them,
// matching gradleAndroidRunCmd.
//
// Without the seam the only way a test could reach this command was to make it
// refuse before either tool ran, so every case it covered was a refusal and the
// successful path — which is what the command exists to do — had no root-level
// coverage at all. The wiring stays in xcodeIOSCmd, so production behaviour is
// unchanged.
func xcodeIOSRunCmd(sec appbuild.XcodeSecurityOps, builder appbuild.XcodeBuildOps) *cli.Command {
	return &cli.Command{
		Name:  subCmdRun,
		Usage: "run the iOS build-logic core (artifact-name, signing, metadata, xcconfig, archive, export, list)",
		Description: `Runs the forge-ci iOS build sequence in one step: compose the artifact
   name, set up code signing (when --enable-code-signing), resolve metadata,
   decode the xcconfig, archive, export the IPA, and list artifacts. The macOS
   host setup (xcode-select, brew, xcodegen) stays in the forge YAML.

   This verb owns the signing state it creates. On every exit, successful or
   not, it restores the keychain search list, deletes the keychain it made and
   removes the staged certificate, profile and xcconfig.

   The encoded bodies come from the environment, never argv: the optional
   .xcconfig in XCCONFIG_BASE64, the export-options.plist a signed export
   needs in EXPORT_OPTIONS_BASE64, and with signing the certificate, its
   passphrase and the profile in IOS_SIGNING_CERTIFICATE_BASE64,
   IOS_SIGNING_CERTIFICATE_PASSPHRASE and PROVISIONING_PROFILE_BASE64.

EXAMPLE:
   forge-ci build xcode-ios run --scheme MyApp --configuration Release --enable-code-signing`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagArtifactName, Sources: cli.EnvVars("ARTIFACT_NAME"), Usage: "exact artifact name (overrides the derived name)"},
			&cli.StringFlag{Name: flagRepositoryName, Sources: cli.EnvVars("REPOSITORY_NAME"), Usage: "repository basename used to derive the default name"},
			&cli.BoolFlag{Name: "include-tag", Sources: cli.EnvVars("INCLUDE_TAG"), Usage: "append the git tag/ref to the artifact name"},
			&cli.StringFlag{Name: "ref-name", Sources: cienv.RefName(), Usage: "ref/tag appended when --include-tag is set"},
			&cli.StringFlag{Name: flagWorkspace, Sources: cli.EnvVars("WORKSPACE"), Usage: "path to the .xcworkspace"},
			&cli.StringFlag{Name: flagProject, Sources: cli.EnvVars("PROJECT"), Usage: "path to the .xcodeproj (fallback when no workspace)"},
			&cli.StringFlag{Name: "scheme", Sources: cli.EnvVars("SCHEME"), Usage: "xcodebuild scheme"},
			&cli.StringFlag{Name: "configuration", Sources: cli.EnvVars("CONFIGURATION"), Usage: "xcodebuild configuration (e.g. Release)"},
			&cli.StringFlag{Name: "destination", Sources: cli.EnvVars("DESTINATION"), Usage: "xcodebuild destination"},
			&cli.StringFlag{Name: "build-number", Sources: cli.EnvVars("BUILD_NUMBER"), Usage: "CURRENT_PROJECT_VERSION to set"},
			&cli.BoolFlag{Name: "enable-code-signing", Value: true, Sources: cli.EnvVars("ENABLE_CODE_SIGNING"), Usage: "set up signing and export a signed IPA"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			xcconfigBase64, err := secret.Resolve("", "XCCONFIG_BASE64")
			if err != nil {
				return err
			}

			exportOptionsBase64, err := secret.Resolve("", "EXPORT_OPTIONS_BASE64")
			if err != nil {
				return err
			}

			var certBase64, certPassphrase, profileBase64, profilesDir string

			if cmd.Bool("enable-code-signing") {
				if profilesDir, err = provisioningProfilesDir(); err != nil {
					return err
				}

				if certBase64, err = secret.Resolve("", "IOS_SIGNING_CERTIFICATE_BASE64"); err != nil {
					return err
				}

				if certPassphrase, err = secret.Resolve("", "IOS_SIGNING_CERTIFICATE_PASSPHRASE"); err != nil {
					return err
				}

				if profileBase64, err = secret.Resolve("", "PROVISIONING_PROFILE_BASE64"); err != nil {
					return err
				}
			}

			tempRoot, err := cienv.TempRoot("")
			if err != nil {
				return err
			}

			return deps.FromCmd(ctx, cmd, func(d *deps.Deps) error {
				return appbuild.XcodeReleaseBuild(ctx, d.OutputSink, sec, builder, deps.Annotator(cmd), os.Stderr, os.Stderr, appbuild.XcodeReleaseBuildInput{
					ArtifactName:            cmd.String(flagArtifactName),
					RepositoryName:          cmd.String(flagRepositoryName),
					IncludeTag:              cmd.Bool("include-tag"),
					RefName:                 cmd.String("ref-name"),
					Workspace:               cmd.String(flagWorkspace),
					Project:                 cmd.String(flagProject),
					Scheme:                  cmd.String("scheme"),
					Configuration:           cmd.String("configuration"),
					Destination:             cmd.String("destination"),
					BuildNumber:             cmd.String("build-number"),
					EnableCodeSigning:       cmd.Bool("enable-code-signing"),
					CertBase64:              certBase64,
					CertPassphrase:          certPassphrase,
					PPBase64:                profileBase64,
					ProvisioningProfilesDir: profilesDir,
					TempRoot:                tempRoot,
					XCConfigBase64:          xcconfigBase64,
					ExportOptionsBase64:     exportOptionsBase64,
				})
			})
		},
	}
}

func xcodeIOSCmd() *cli.Command {
	return &cli.Command{
		Name:  "xcode-ios",
		Usage: "xcode-ios build pipeline (macOS-only; workflows install forge-ci on the macOS host)",
		Commands: []*cli.Command{
			xcodeIOSRunCmd(xcode.NewSecurity(), xcode.NewBuild()),
		},
	}
}

// provisioningProfilesDir is where Xcode looks for installed provisioning
// profiles: ~/Library/MobileDevice/Provisioning Profiles of the job user.
func provisioningProfilesDir() (string, error) {
	home, err := jobuser.Home()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, "Library", "MobileDevice", "Provisioning Profiles"), nil
}
