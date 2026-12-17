// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package release wires `forge-ci release <subcmd>`.
//
// The subcommand tree groups related operations:
//
//   - gpg.go         — `gpg <import|cleanup>` lifecycle of the release GPG key
//   - resolve.go     — `resolve-metadata` release metadata helper
//   - attachments.go — `upload-attachments` release attachments
//   - assemble.go    — `assemble` (canonical release file set)
//   - artifacts.go   — `sign`, `download-artifacts`, `sbom-bundle` (bundle layered SBOMs)
//   - checksums.go   — `checksums` (write the SHA256 manifest)
//   - create.go      — `create` (create the platform release)
//   - notes.go       — `notes`
package release

import (
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli/cmdmeta"
)

const (
	commandSetup   = "setup"
	commandCleanup = "cleanup"
)

// New returns the `release` subgroup command tree.
func New() *cli.Command {
	return &cli.Command{
		Name:  "release",
		Usage: "release-flow helpers (GPG lifecycle, signing, checksums, notes, create, attachments, …)",
		Commands: slices.Concat(
			cmdmeta.WithCategory("Assemble & publish",
				resolveMetadataCmd(), assembleCmd(), prepareDistCmd(), assembleDistCmd(), gatherExportsCmd(), downloadArtifactsCmd(), checksumsCmd(),
				notesCmd(), sbomBundleCmd(), filesGroup(), uploadAttachmentsCmd(), signPublishContextCmd(), publishCmd(), publishSelfRuntimeCLICmd(),
				assetRetentionCmd()),
			cmdmeta.WithCategory("Sign", gpgGroup(), sshGroup(), signCmd(), signStageCmd(), provenanceCmd()),
			cmdmeta.WithCategory("Verify (trust boundary)", distDigestCmd()),
		),
	}
}

// ValidateCommands returns the release's trust-boundary checks, which
// `forge-ci validate` registers beside its other checks: validate assembly,
// dist, published, release-request and release-tag. Their implementation stays here,
// beside the release verbs whose artifacts they check.
// ValidateCommands returns the trust-boundary verification commands mounted
// directly under `forge-ci validate`.
func ValidateCommands() []*cli.Command {
	return []*cli.Command{validateAssemblyCmd(), verifyDistCmd(), validatePublishedCmd()}
}

// ValidateReleaseCommands returns the release-specific verification commands
// mounted under `forge-ci validate release`.
func ValidateReleaseCommands() []*cli.Command {
	return []*cli.Command{verifyRequestCmd(), verifyTagCmd()}
}
