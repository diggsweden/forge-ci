// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package hostedblob

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransfer_ExactBytesAndRedactedFailures(t *testing.T) {
	const (
		body       = "approved source bundle"
		credential = "url-secret-canary"
	)

	var requests atomic.Int32

	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)

		if request.URL.Query().Get("signature") != credential || request.Header.Get("Authorization") != "" {
			t.Error("signed request did not use only its URL credential")
		}

		switch request.URL.Path {
		case "/redirect":
			response.Header().Set("Location", "/blob?signature="+credential)
			response.WriteHeader(http.StatusTemporaryRedirect)
		case "/changed":
			_, _ = io.WriteString(response, "changed")
		case "/blob":
			switch request.Method {
			case http.MethodPut:
				data, err := io.ReadAll(request.Body)
				if err != nil || string(data) != body {
					t.Error("unexpected upload body")
				}

				response.WriteHeader(http.StatusCreated)
			case http.MethodGet:
				_, _ = io.WriteString(response, body)
			default:
				t.Error("unexpected method")
			}
		default:
			t.Error("unexpected storage path")
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	file := filepath.Join(dir, "bundle")
	urlFile := filepath.Join(dir, "url")
	setURL := func(origin, path string) {
		t.Helper()
		require.NoError(t, os.WriteFile(urlFile, []byte(origin+path+"?signature="+credential+"\n"), 0o600))
	}
	setURL(server.URL, "/blob")
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	in := Request{Direction: "upload", Origin: server.URL, URLFile: urlFile, File: file, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
	receipt, err := transfer(t.Context(), server.Client(), in)
	require.NoError(t, err)
	require.Equal(t, Receipt{Direction: "upload", SHA256: in.SHA256, Bytes: len(body)}, receipt)
	wrong := in
	wrong.SHA256 = strings.Repeat("a", 64)
	_, err = transfer(t.Context(), server.Client(), wrong)
	require.ErrorContains(t, err, "expected SHA-256")
	require.EqualValues(t, 1, requests.Load())

	in.Direction, in.File = "download", filepath.Join(dir, "download")
	receipt, err = transfer(t.Context(), server.Client(), in)
	require.NoError(t, err)
	require.Equal(t, "download", receipt.Direction)

	data, err := os.ReadFile(in.File)
	require.NoError(t, err)
	require.Equal(t, body, string(data))

	info, err := os.Stat(in.File)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	_, err = transfer(t.Context(), server.Client(), in)
	require.ErrorContains(t, err, "new file")

	in.File = filepath.Join(dir, "refused")

	setURL(server.URL, "/redirect")
	_, err = transfer(t.Context(), server.Client(), in)
	require.ErrorContains(t, err, "307")
	require.NotContains(t, err.Error(), credential)
	require.EqualValues(t, 3, requests.Load())
	setURL(server.URL, "/changed")
	_, err = transfer(t.Context(), server.Client(), in)
	require.ErrorContains(t, err, "did not match")
	require.NoFileExists(t, in.File)
	setURL("https://other.invalid", "/blob")

	_, err = transfer(t.Context(), server.Client(), in)
	require.ErrorContains(t, err, "approved storage origin")
	require.NotContains(t, err.Error(), credential)
	require.EqualValues(t, 4, requests.Load())
}
