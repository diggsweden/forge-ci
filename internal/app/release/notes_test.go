// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/testfs"
)

func TestPrepareNotes_ExtractionFailureLeavesExistingNotesUntouched(t *testing.T) {
	t.Parallel()
	fsys := testfs.NewReal(t)
	fsys.WriteFile("CHANGELOG.md", []byte("## [1.2.3]\n- selected\n\n## [1.2.2]\n- old\n"))
	in := apprelease.PrepareNotesInput{
		ChangelogFile: filepath.Join(fsys.Root, "CHANGELOG.md"),
		TargetFile:    filepath.Join(fsys.Root, "notes.md"), ReleaseVersion: "v1.2.3",
	}

	if err := apprelease.PrepareNotes(t.Context(), io.Discard, in); err != nil {
		t.Fatal(err)
	}

	want := "## [1.2.3]\n- selected\n"
	if got := readFile(t, in.TargetFile); got != want {
		t.Fatalf("notes = %q, want %q", got, want)
	}

	in.ReleaseVersion = "v9.9.9"
	if err := apprelease.PrepareNotes(t.Context(), io.Discard, in); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("missing version must fail instead of producing a fallback: %v", err)
	}

	if got := readFile(t, in.TargetFile); got != want {
		t.Fatalf("failed extraction replaced existing notes: %q", got)
	}
}

// The stub is opt-in and covers only a missing section: a duplicate section
// is a broken changelog and still fails.
func TestPrepareNotes_StubMissingSection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, changelog, want string
		wantErr               bool
	}{
		{name: "present", changelog: "## [1.2.3]\n- selected\n", want: "## [1.2.3]\n- selected\n"},
		{name: "missing", changelog: "## [1.2.2]\n- old\n", want: "# Release v1.2.3\n\nRelease created from commit abc123\n"},
		{name: "duplicate", changelog: "## [1.2.3]\n- one\n\n## [1.2.3]\n- two\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fsys := testfs.NewReal(t)
			fsys.WriteFile("CHANGELOG.md", []byte(tc.changelog))
			in := apprelease.PrepareNotesInput{
				ChangelogFile: filepath.Join(fsys.Root, "CHANGELOG.md"), TargetFile: filepath.Join(fsys.Root, "notes.md"),
				ReleaseVersion: "v1.2.3", ReleaseCommit: "abc123", StubMissingSection: true,
			}

			err := apprelease.PrepareNotes(t.Context(), io.Discard, in)
			if tc.wantErr {
				if !errors.Is(err, errs.ErrValidation) {
					t.Fatalf("err = %v, want a validation refusal", err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if got := readFile(t, in.TargetFile); got != tc.want {
				t.Fatalf("notes = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrepareNotes_CopiesSourceWhenPresent(t *testing.T) {
	t.Parallel()
	fsys := testfs.NewReal(t)
	dir := fsys.Root
	src := filepath.Join(dir, "src.md")
	tgt := filepath.Join(dir, "release-notes.md")
	body := "## v1.0.0\n- thing\n"
	fsys.WriteFile("src.md", []byte(body))

	var buf bytes.Buffer

	err := apprelease.PrepareNotes(context.Background(), &buf, apprelease.PrepareNotesInput{
		SourceFile: src, TargetFile: tgt,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, tgt); got != body {
		t.Errorf("target = %q, want copy of source", got)
	}

	if !strings.Contains(buf.String(), "Using git-cliff generated release notes") {
		t.Errorf("output = %q", buf.String())
	}

	if !strings.Contains(buf.String(), "Changelog artifact found") {
		t.Errorf("output = %q", buf.String())
	}
}

func TestPrepareNotes_EmptySourceFallsBackToVersionStub(t *testing.T) {
	t.Parallel()
	fsys := testfs.NewReal(t)
	dir := fsys.Root
	src := filepath.Join(dir, "src.md")
	tgt := filepath.Join(dir, "release-notes.md")
	// A 0-byte source (git-cliff produced no commits in range) must not be
	// copied verbatim — that would publish empty notes. It falls through to
	// the version stub.
	fsys.WriteFile("src.md", []byte{})

	var buf bytes.Buffer

	err := apprelease.PrepareNotes(context.Background(), &buf, apprelease.PrepareNotesInput{
		SourceFile: src, TargetFile: tgt, ReleaseVersion: "v1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, tgt); !strings.Contains(got, "# Release v1.0.0") {
		t.Errorf("target = %q, want fallback stub", got)
	}

	if !strings.Contains(buf.String(), "creating fallback") {
		t.Errorf("output = %q, want fallback path", buf.String())
	}
}

// TestPrepareNotes_StubCitesTheCommitOnlyWhenGivenOne covers the version stub
// written when there is no source to copy. It always carries the version
// heading; the commit line appears only when a commit was supplied, so the
// published notes never claim to come from a commit nobody named.
func TestPrepareNotes_StubCitesTheCommitOnlyWhenGivenOne(t *testing.T) {
	t.Parallel()

	const commitLine = "Release created from commit"

	for name, commit := range map[string]string{
		"commit supplied": "abcdef0",
		"no commit":       "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fsys := testfs.NewReal(t)
			dir := fsys.Root
			tgt := filepath.Join(dir, "release-notes.md")

			var buf bytes.Buffer

			err := apprelease.PrepareNotes(context.Background(), &buf, apprelease.PrepareNotesInput{
				SourceFile:     filepath.Join(dir, "missing.md"),
				TargetFile:     tgt,
				ReleaseVersion: "v1.0.0",
				ReleaseCommit:  commit,
			})
			if err != nil {
				t.Fatal(err)
			}

			got := readFile(t, tgt)
			if !strings.Contains(got, "# Release v1.0.0") {
				t.Errorf("target missing the version heading\nfull: %s", got)
			}

			switch cited := strings.Contains(got, commitLine+" "+commit); {
			case commit != "" && !cited:
				t.Errorf("target should cite commit %q\nfull: %s", commit, got)
			case commit == "" && strings.Contains(got, commitLine):
				t.Errorf("target should not mention a commit\nfull: %s", got)
			}

			if !strings.Contains(buf.String(), "creating fallback") {
				t.Errorf("output = %q", buf.String())
			}
		})
	}
}

// TestPrepareNotes_LeavesAnEmptyFileRatherThanNoFile is the last rung of the
// precedence: no source to copy and no version to stub. It still creates the
// target, because everything downstream is entitled to a notes file existing.
func TestPrepareNotes_LeavesAnEmptyFileRatherThanNoFile(t *testing.T) {
	t.Parallel()
	fsys := testfs.NewReal(t)
	dir := fsys.Root
	tgt := filepath.Join(dir, "release-notes.md")

	err := apprelease.PrepareNotes(context.Background(), &bytes.Buffer{}, apprelease.PrepareNotesInput{
		SourceFile: filepath.Join(dir, "missing.md"),
		TargetFile: tgt,
	})
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(tgt)
	if err != nil {
		t.Fatal(err)
	}

	if info.Size() != 0 {
		t.Errorf("target should be empty, got %d bytes", info.Size())
	}
}

func TestPrepareNotes_DefaultsForFileNames(t *testing.T) {
	fsys := testfs.NewReal(t)
	fsys.Chdir()

	if err := apprelease.PrepareNotes(context.Background(), &bytes.Buffer{}, apprelease.PrepareNotesInput{
		ReleaseVersion: "v1.0.0",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat("release-notes.md"); err != nil {
		t.Errorf("default target not created: %v", err)
	}
}

// TestPrepareNotes_ReadsTheDefaultSource covers the other default. The test
// above supplies no source file at all, so it exercises the version stub and
// never the default source name: a changed or misspelled default would stop
// the git-cliff output from being picked up, and every release would ship the
// stub instead of its changelog with nothing failing.
func TestPrepareNotes_ReadsTheDefaultSource(t *testing.T) {
	fsys := testfs.NewReal(t)
	fsys.Chdir()

	const changelog = "## v1.0.0\n\n- feat: the change this release is about\n"

	fsys.WriteFile("ReleasenotesTmp", []byte(changelog))

	if err := apprelease.PrepareNotes(context.Background(), &bytes.Buffer{}, apprelease.PrepareNotesInput{
		ReleaseVersion: "v1.0.0",
	}); err != nil {
		t.Fatal(err)
	}

	if got := string(fsys.ReadFile("release-notes.md")); got != changelog {
		t.Errorf("release-notes.md = %q, want the default source copied verbatim %q", got, changelog)
	}
}
