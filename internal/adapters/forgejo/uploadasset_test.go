// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/adapters/forgejo"
	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/output"
)

// UploadReleaseAsset was uncovered. It is how a signature, a checksum
// file or an SBOM reaches a published release, and it resolves the
// repository from the runner environment rather than from an argument --
// so an incorrectly resolved repository publishes a release artifact to the wrong
// project.

// assetUpload records the attachment and the paths the client requested.
type assetUpload struct {
	releasePath string
	uploadPath  string
	filename    string
	body        string
	// rawBody is the multipart payload exactly as it went over the wire.
	// Go's multipart reader applies filepath.Base to Part.FileName(), so
	// the parsed header cannot distinguish a full path sent by the client
	// from a basename -- only the raw Content-Disposition can.
	rawBody string
}

type releaseAssetTransport func(*http.Request) (*http.Response, error)

func (f releaseAssetTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newAssetUploadClient(t *testing.T, rec *assetUpload) *http.Client {
	t.Helper()

	handler := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case strings.Contains(request.URL.Path, "/releases/tags/"):
			rec.releasePath = request.URL.Path

			response.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(response, `{"id":42,"tag_name":"v1.0.0"}`)

		case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/assets"):
			if rec.filename == "" {
				_, _ = io.WriteString(response, `[]`)

				return
			}

			type assetEntry struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
				Size int    `json:"size"`
			}

			if err := json.NewEncoder(response).Encode([]assetEntry{
				{ID: 1, Name: rec.filename, Size: len(rec.body)},
			}); err != nil {
				http.Error(response, err.Error(), http.StatusInternalServerError)
			}
		case request.Method == http.MethodPost && strings.Contains(request.URL.Path, "/assets"):
			rec.uploadPath = request.URL.Path

			if raw, err := io.ReadAll(request.Body); err == nil {
				rec.rawBody = string(raw)
				request.Body = io.NopCloser(strings.NewReader(rec.rawBody))
			}

			if file, header, err := request.FormFile("attachment"); err == nil {
				rec.filename = header.Filename

				body, _ := io.ReadAll(file)
				rec.body = string(body)

				_ = file.Close()
			}

			response.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(response, `{"id":1,"name":"asset"}`)

		default:
			http.Error(response, "unexpected "+request.Method+" "+request.URL.Path, http.StatusNotFound)
		}
	})

	return &http.Client{Transport: releaseAssetTransport(func(req *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		response := recorder.Result()
		response.Request = req

		return response, nil
	})}
}

// TestUploadReleaseAsset_UploadsUnderTheBasenameOnly is the claim worth
// holding. The asset name sent to the forge is filepath.Base of the local
// path: the local layout ("dist/linux-amd64/app.tar.gz") is an artifact
// of the build, and sending it as the attachment name would either be
// rejected or publish an asset whose name carries directories.
func TestUploadReleaseAsset_UploadsUnderTheBasenameOnly(t *testing.T) {
	t.Parallel()

	var rec assetUpload

	client := newAssetUploadClient(t, &rec)

	dir := t.TempDir()
	nested := filepath.Join(dir, "dist", "linux-amd64")

	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	asset := filepath.Join(nested, "app.tar.gz")
	if err := os.WriteFile(asset, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	provider := &forgejo.Provider{
		Env: envMap(map[string]string{
			"FORGEJO_TOKEN":      "tok",
			"FORGEJO_REPOSITORY": "examplescope/myapp",
		}),
		HTTPClient: client,
		ServerURL:  "https://forgejo.invalid",
	}

	plan := apprelease.ValidatePublishedInput{Repository: "examplescope/myapp", Tag: "v1.0.0", Assets: []string{asset}}

	validate := func() error {
		return apprelease.ValidatePublishedRelease(t.Context(), provider, io.Discard, output.Annotator{}, plan)
	}
	if err := validate(); !errors.Is(err, errs.ErrValidation) || !strings.Contains(err.Error(), "missing app.tar.gz") {
		t.Fatalf("before upload, want validation error naming missing app.tar.gz, got %v", err)
	}

	rec.releasePath = "" // Check the upload's own lookup, independently of validation.

	if err := provider.UploadReleaseAsset(t.Context(), plan.Repository, plan.Tag, asset); err != nil {
		t.Fatalf("UploadReleaseAsset: %v", err)
	}

	if rec.filename != "app.tar.gz" {
		t.Errorf("attachment name = %q, want app.tar.gz", rec.filename)
	}

	// The wire bytes, not the parsed header: Go's multipart reader
	// applies filepath.Base itself, so a client that sent the full path
	// would still parse as "app.tar.gz" here. Only the raw
	// Content-Disposition shows what was actually transmitted, and a
	// forge that does not normalise would publish it as sent.
	if !strings.Contains(rec.rawBody, `filename="app.tar.gz"`) {
		t.Errorf("Content-Disposition does not carry the bare basename:\n%s", firstLines(rec.rawBody, 4))
	}

	if strings.Contains(rec.rawBody, "dist/") || strings.Contains(rec.rawBody, "linux-amd64") {
		t.Errorf("the local directory layout went over the wire:\n%s", firstLines(rec.rawBody, 4))
	}

	// The repository came from the runner environment, not from a
	// hardcoded default.
	if !strings.Contains(rec.releasePath, "/examplescope/myapp/") {
		t.Errorf("release lookup path = %q, want the repository from the environment", rec.releasePath)
	}

	if rec.body != "payload" {
		t.Errorf("uploaded body = %q, want the file's contents", rec.body)
	}

	if rec.uploadPath != "/api/v1/repos/examplescope/myapp/releases/42/assets" {
		t.Errorf("attachment posted to %q, want the release resolved from the tag", rec.uploadPath)
	}

	if err := validate(); err != nil {
		t.Fatalf("read-back after upload: %v", err)
	}
}

// TestUploadReleaseAsset_Refusals covers the inputs that must not reach
// the forge. An empty tag would resolve "the release named empty"; an
// unset repository would otherwise be split into empty owner and name
// and post to a path made of slashes.
func TestUploadReleaseAsset_Refusals(t *testing.T) {
	t.Parallel()

	asset := filepath.Join(t.TempDir(), "app.tar.gz")
	if err := os.WriteFile(asset, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
		repo string
		tag  string
		file string
	}{
		{
			name: "no tag",
			env:  map[string]string{"FORGEJO_TOKEN": "tok"},
			repo: "examplescope/myapp",
			tag:  "",
			file: asset,
		},
		{
			name: "no repository",
			env:  map[string]string{"FORGEJO_TOKEN": "tok"},
			tag:  "v1.0.0",
			file: asset,
		},
		{
			name: "a repository with no owner",
			env:  map[string]string{"FORGEJO_TOKEN": "tok"},
			repo: "myapp",
			tag:  "v1.0.0",
			file: asset,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var rec assetUpload

			client := newAssetUploadClient(t, &rec)

			provider := &forgejo.Provider{
				Env:        envMap(tc.env),
				HTTPClient: client,
				ServerURL:  "https://forgejo.invalid",
			}

			err := provider.UploadReleaseAsset(context.Background(), tc.repo, tc.tag, tc.file)
			if !errors.Is(err, errs.ErrUsage) {
				t.Fatalf("err = %v, want ErrUsage", err)
			}

			if rec.uploadPath != "" {
				t.Errorf("an upload was attempted anyway, to %q", rec.uploadPath)
			}
		})
	}
}

// TestUploadReleaseAsset_MissingFileIsNotAnUpload keeps a local mistake
// from being reported as a forge failure, and from creating an empty
// attachment on a real release.
func TestUploadReleaseAsset_MissingFileIsNotAnUpload(t *testing.T) {
	t.Parallel()

	var rec assetUpload

	client := newAssetUploadClient(t, &rec)

	provider := &forgejo.Provider{
		Env: envMap(map[string]string{
			"FORGEJO_TOKEN":      "tok",
			"FORGEJO_REPOSITORY": "examplescope/myapp",
		}),
		HTTPClient: client,
		ServerURL:  "https://forgejo.invalid",
	}

	err := provider.UploadReleaseAsset(context.Background(), "examplescope/myapp", "v1.0.0",
		filepath.Join(t.TempDir(), "not-built.tar.gz"))
	if err == nil {
		t.Fatal("uploading a file that does not exist was accepted")
	}

	if rec.uploadPath != "" {
		t.Errorf("an attachment was posted for a file that does not exist: %q", rec.uploadPath)
	}
}

// firstLines trims a body down to something legible in a failure.
func firstLines(body string, n int) string {
	lines := strings.Split(body, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}

	return strings.Join(lines, "\n")
}
