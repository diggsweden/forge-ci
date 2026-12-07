// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/diggsweden/forge-ci/internal/cliio"
	domainrelease "github.com/diggsweden/forge-ci/internal/domain/release"
)

// PrepareNotesInput drives `release notes`.
type PrepareNotesInput struct {
	SourceFile     string // default "ReleasenotesTmp"
	TargetFile     string // default domainrelease.DefaultReleaseNotesFile
	ReleaseVersion string
	ReleaseCommit  string
	ChangelogFile  string // when set, extract ReleaseVersion
	// StubMissingSection writes the version stub when ChangelogFile has no
	// ReleaseVersion section; a duplicate section still fails.
	StubMissingSection bool
}

// PrepareNotes writes the target release-notes file. Source priority:
//
//  1. SourceFile exists and non-empty → copy verbatim.
//  2. ReleaseVersion set → write a fallback "# Release vX.Y.Z" header,
//     plus "Release created from commit ABC" when ReleaseCommit is set.
//  3. otherwise → create the target file empty, truncating an existing one so
//     it cannot carry a previous run's notes into this release.
func PrepareNotes(_ context.Context, out io.Writer, in PrepareNotesInput) error {
	src := in.SourceFile
	if src == "" {
		src = "ReleasenotesTmp"
	}

	tgt := in.TargetFile
	if tgt == "" {
		tgt = domainrelease.DefaultReleaseNotesFile
	}

	if in.ChangelogFile != "" {
		body, err := os.ReadFile(in.ChangelogFile)
		if err != nil {
			return fmt.Errorf("read changelog: %w", err)
		}

		section, err := domainrelease.ChangelogSection(string(body), in.ReleaseVersion)
		if in.StubMissingSection && errors.Is(err, domainrelease.ErrNoChangelogSection) {
			_, _ = fmt.Fprintf(out, "%s has no %s section - creating fallback\n", in.ChangelogFile, in.ReleaseVersion)

			return writeNotesStub(tgt, in)
		}

		if err != nil {
			return err
		}

		return cliio.WriteFile(tgt, []byte(section), 0o644)
	}

	// A 0-byte source (git-cliff ran but found no commits in the range)
	// is treated as "no artifact" so we fall through to the version stub
	// below — copying it verbatim would publish empty release notes.
	if info, err := os.Stat(src); err == nil && !info.IsDir() && info.Size() > 0 {
		_, _ = fmt.Fprintf(out, "Changelog artifact found (%d bytes)\n", info.Size())

		data, err := os.ReadFile(src) //nolint:gosec // src is a CLI-flag path.
		if err != nil {
			return fmt.Errorf("read source: %w", err)
		}

		if err := cliio.WriteFile(tgt, data, 0o644); err != nil {
			return fmt.Errorf("write target: %w", err)
		}

		_, _ = fmt.Fprintf(out, "Using git-cliff generated release notes\n")

		return nil
	}

	if in.ReleaseVersion != "" {
		_, _ = fmt.Fprintf(out, "No changelog artifact found - creating fallback\n")

		return writeNotesStub(tgt, in)
	}

	_, _ = fmt.Fprintf(out, "No release notes generated\n")

	// Replace any existing target so this branch always leaves an empty body.
	return cliio.WriteFile(tgt, nil, 0o644)
}

// writeNotesStub writes the fallback body naming the release version and,
// when given, its commit.
func writeNotesStub(tgt string, in PrepareNotesInput) error {
	body := fmt.Sprintf("# Release %s\n\n", in.ReleaseVersion)
	if in.ReleaseCommit != "" {
		body += fmt.Sprintf("Release created from commit %s\n", in.ReleaseCommit)
	}

	return cliio.WriteFile(tgt, []byte(body), 0o644)
}
