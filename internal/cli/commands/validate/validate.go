// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package validate wires `forge-ci validate ...` subcommands using
// urfave/cli v3.
//
// Reusable preconditions live here; checks of an already-produced artifact also
// live under its owning command group. The generated CLI reference owns syntax.
package validate

import (
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli/cmdmeta"
	cmdrelease "github.com/diggsweden/forge-ci/internal/cli/commands/release"
)

// New returns the `validate` subgroup command tree.
//
// Verb convention across the CLI:
//
//   - validate  — a fail-fast PRECONDITION gate run before you act. Most
//     checks are local (semver format, ref-type, namespace, secret presence),
//     but some legitimately reach out read-only (`auth token` hits the platform
//     API, `tag commit` checks remote reachability). The defining trait is
//     "gate the next step," not "offline." These live here in the reusable
//     `validate` group.
//   - artifact checks — RECOMPUTE or CROSS-CHECK an already-produced or remote
//     thing against expected truth (e.g. `validate dist` recomputes the dist
//     digest, `validate published` reads the release back). The release's
//     checks are registered here from the release package, which keeps their
//     implementation; a check of a noun's own file stays with the noun
//     (`config validate`, `container ledger validate`, `release files validate`).
//
// Several validate subcommands read "verify …" in their Usage (signature checks,
// remote-reachability checks); that wording is intentional where the check
// cross-checks something rather than asserting a local fact.
func New() *cli.Command {
	return &cli.Command{
		Name:  "validate",
		Usage: "precondition, policy and signature checks for release workflows",
		Description: `Validation gates the next operation. Some checks are local; others
make read-only provider calls, such as "validate auth token".

Release trust-boundary checks are here too: "validate dist" recomputes a
distribution digest, and "validate published" reads a release back. A check
of a noun's own file stays with the noun: "config validate", "container
ledger validate" and "release files validate".

"report status" renders collected outcomes; it is not a validation gate.`,
		Commands: slices.Concat(
			cmdmeta.WithCategory("Release pre-flight gates",
				prerequisitesCmd(), releaseGroup(), eventContextCmd(), isolationCmd(), jobGraphCmd(), tagGroup(), workflowDefaultsCmd(), changelogCmd()),
			cmdmeta.WithCategory("Release trust boundary", cmdrelease.ValidateCommands()...),
			cmdmeta.WithCategory("Auth & secrets", authGroup()),
			cmdmeta.WithCategory("Signature & signing", signatureGroup(), signingGroup()),
			cmdmeta.WithCategory("Ecosystem checks", cargoCmd(), jvmReproducibilityCmd(), restrictedProfileCmd()),
		),
	}
}

func releaseGroup() *cli.Command {
	return &cli.Command{
		Name:  "release",
		Usage: "release author, provider, request and tag checks",
		Commands: append(
			[]*cli.Command{releaseAuthorCmd(), releaseProviderCmd()},
			cmdrelease.ValidateReleaseCommands()...,
		),
	}
}

const nameSignature = "signature"

func signatureGroup() *cli.Command {
	return &cli.Command{
		Name:     nameSignature,
		Usage:    "verify release artifact and container signatures",
		Commands: []*cli.Command{artifactSignatureCmd(), containerSignatureCmd()},
	}
}

func signingGroup() *cli.Command {
	return &cli.Command{
		Name:  "signing",
		Usage: "validate signing keys, allowed signers, GPG keys and transparency privacy",
		Commands: []*cli.Command{
			allowedSignersCmd(),
			gpgKeysCmd(),
			signingKeyCmd(),
			signingPrivacyCmd(),
			sshSigningKeyCmd(),
		},
	}
}
