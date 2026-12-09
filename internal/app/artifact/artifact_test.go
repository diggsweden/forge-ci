// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package artifact_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	appartifact "github.com/diggsweden/forge-ci/internal/app/artifact"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/testutil/fakeoutputsink"
)

// fakeArtifacts implements both run-artifact roles and records the input.
type fakeArtifacts struct {
	gotUpload   provider.RunArtifactUpload
	gotDownload provider.RunArtifactDownload
	downloads   int
	info        provider.RunArtifactInfo
	err         error
}

func (f *fakeArtifacts) UploadRunArtifact(_ context.Context, in provider.RunArtifactUpload) (provider.RunArtifactInfo, error) {
	f.gotUpload = in

	return f.info, f.err
}

func (f *fakeArtifacts) DownloadRunArtifact(_ context.Context, in provider.RunArtifactDownload) (provider.RunArtifactInfo, error) {
	f.downloads++
	f.gotDownload = in

	return f.info, f.err
}

func TestDownload_HappyPath(t *testing.T) {
	t.Parallel()

	fake := &fakeArtifacts{info: provider.RunArtifactInfo{Name: "dist", ID: "42", Bytes: 123, FileCount: 3}}
	sink := fakeoutputsink.New(t)

	got, err := appartifact.Download(context.Background(), fake, sink, nil, provider.RunArtifactDownload{Name: "dist", Dir: "out"})
	if err != nil {
		t.Fatal(err)
	}

	if got.ID != "42" || fake.gotDownload.Name != "dist" || fake.gotDownload.Dir != "out" {
		t.Errorf("download did not pass input through: %+v", fake.gotDownload)
	}

	if sink.Single("artifact-name") != "dist" || sink.Single("artifact-id") != "42" {
		t.Errorf("sink missing artifact keys: name=%q id=%q", sink.Single("artifact-name"), sink.Single("artifact-id"))
	}
}

func TestDownload_PropagatesOutputSinkFailure(t *testing.T) {
	t.Parallel()

	sink := fakeoutputsink.New(t)
	if err := sink.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	fake := &fakeArtifacts{info: provider.RunArtifactInfo{Name: "dist", ID: "42"}}

	_, err := appartifact.Download(context.Background(), fake, sink, nil, provider.RunArtifactDownload{Name: "dist", Dir: "out"})
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("output failure = %v, want ErrValidation", err)
	}
}

func TestDownload_Validation(t *testing.T) {
	t.Parallel()

	sink := fakeoutputsink.New(t)
	ctx := context.Background()

	// No selector at all is a usage error (exit 2), symmetric with Upload —
	// not a data-level validation failure.
	if _, err := appartifact.Download(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactDownload{Dir: "out"}); !errors.Is(err, errs.ErrUsage) {
		t.Errorf("no selector: err = %v, want ErrUsage", err)
	}

	// Both selectors is also a usage error.
	if _, err := appartifact.Download(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactDownload{Name: "dist", Pattern: "d*", Dir: "out"}); !errors.Is(err, errs.ErrUsage) {
		t.Errorf("both selectors: err = %v, want ErrUsage", err)
	}

	// A *given* but malformed name (multi-line) stays a data-level validation
	// failure — distinct from a missing one.
	if _, err := appartifact.Download(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactDownload{Name: "bad\nname", Dir: "out"}); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("malformed name: err = %v, want ErrValidation", err)
	}

	if _, err := appartifact.Download(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactDownload{Name: "dist", Dir: ""}); !errors.Is(err, errs.ErrUsage) {
		t.Errorf("empty dir: err = %v, want ErrUsage", err)
	}
}

func TestUpload_Validation(t *testing.T) {
	t.Parallel()

	sink := fakeoutputsink.New(t)
	ctx := context.Background()

	// Neither dir nor files.
	if _, err := appartifact.Upload(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactUpload{Name: "dist"}); !errors.Is(err, errs.ErrUsage) {
		t.Errorf("no dir/files: err = %v, want ErrUsage", err)
	}

	if _, err := appartifact.Upload(ctx, &fakeArtifacts{}, sink, nil, provider.RunArtifactUpload{Name: "a\nb", Dir: "d"}); !errors.Is(err, errs.ErrValidation) {
		t.Errorf("bad name: err = %v, want ErrValidation", err)
	}
}

// TestUpload_DefaultsIfNoFilesPolicy proves the safe default is applied
// when the caller leaves the policy empty.
func TestUpload_DefaultsIfNoFilesPolicy(t *testing.T) {
	t.Parallel()

	fake := &fakeArtifacts{info: provider.RunArtifactInfo{Name: "dist"}}

	if _, err := appartifact.Upload(context.Background(), fake, fakeoutputsink.New(t), nil, provider.RunArtifactUpload{Name: "dist", Dir: "d"}); err != nil {
		t.Fatal(err)
	}

	if fake.gotUpload.IfNoFiles != provider.IfNoFilesError {
		t.Errorf("IfNoFiles default = %q, want %q", fake.gotUpload.IfNoFiles, provider.IfNoFilesError)
	}
}

// TestUpload_RetentionPolicy: zero (the forge default) and a positive value
// reach the uploader unchanged; a negative retention is a usage error and no
// upload is attempted.
func TestUpload_RetentionPolicy(t *testing.T) {
	t.Parallel()

	for days, wantErr := range map[int]bool{0: false, 30: false, -1: true} {
		fake := &fakeArtifacts{info: provider.RunArtifactInfo{Name: "dist"}}
		_, err := appartifact.Upload(context.Background(), fake, fakeoutputsink.New(t), nil, provider.RunArtifactUpload{Name: "dist", Dir: "d", RetentionDays: days})

		if wantErr {
			if !errors.Is(err, errs.ErrUsage) || fake.gotUpload.Name != "" {
				t.Errorf("retention %d: err = %v, upload = %+v; want ErrUsage and no upload", days, err, fake.gotUpload)
			}

			continue
		}

		if err != nil || fake.gotUpload.RetentionDays != days {
			t.Errorf("retention %d: err = %v, forwarded %d", days, err, fake.gotUpload.RetentionDays)
		}
	}
}

type fakeDeleter struct {
	got     provider.RunArtifactDelete
	deleted int
	err     error
}

func (f *fakeDeleter) DeleteRunArtifact(_ context.Context, in provider.RunArtifactDelete) (int, error) {
	f.got = in

	return f.deleted, f.err
}

func TestDelete_ValidatesNameAndReportsSummary(t *testing.T) {
	t.Parallel()

	t.Run("missing name is usage error", func(t *testing.T) {
		t.Parallel()

		f := &fakeDeleter{}

		_, err := appartifact.Delete(context.Background(), f, nil, provider.RunArtifactDelete{})
		if !errors.Is(err, errs.ErrUsage) {
			t.Fatalf("err = %v, want ErrUsage", err)
		}
	})

	t.Run("invalid name rejected before provider call", func(t *testing.T) {
		t.Parallel()

		f := &fakeDeleter{}

		_, err := appartifact.Delete(context.Background(), f, nil, provider.RunArtifactDelete{Name: "bad\nname"})
		if err == nil || f.got.Name != "" {
			t.Fatalf("err = %v, got = %+v; want validation error and no call", err, f.got)
		}
	})

	t.Run("forwards request and prints summary", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		f := &fakeDeleter{deleted: 2}

		n, err := appartifact.Delete(context.Background(), f, &buf, provider.RunArtifactDelete{
			Name:          "runtime-layouts-base-amd64",
			RunID:         "42",
			IgnoreMissing: true,
		})
		if err != nil || n != 2 || f.got.RunID != "42" || !f.got.IgnoreMissing {
			t.Fatalf("n=%d err=%v got=%+v", n, err, f.got)
		}

		if !strings.Contains(buf.String(), "Deleted runtime-layouts-base-amd64 (2 artifact(s))") {
			t.Fatalf("unexpected output: %q", buf.String())
		}
	})

	t.Run("zero deleted with ignore-missing prints no-op line", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		f := &fakeDeleter{deleted: 0}

		n, err := appartifact.Delete(context.Background(), f, &buf, provider.RunArtifactDelete{
			Name:          "missing",
			IgnoreMissing: true,
		})
		if err != nil || n != 0 {
			t.Fatalf("n=%d err=%v", n, err)
		}

		if !strings.Contains(buf.String(), "No artifact named missing to delete") {
			t.Fatalf("unexpected output: %q", buf.String())
		}
	})
}
