// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package trivy_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	"github.com/diggsweden/forge-ci/internal/domain/security"
)

// TestColdMirrorFailure uses real Trivy and no database payloads. A temporary
// registry failure would permit fallback if public repositories were appended.
func TestColdMirrorFailure(t *testing.T) {
	bin := os.Getenv("FORGE_CI_TEST_TRIVY_BIN")
	if bin == "" {
		t.Skip("set FORGE_CI_TEST_TRIVY_BIN to the absolute path of pinned Trivy")
	}

	require.True(t, filepath.IsAbs(bin))

	var outside atomic.Int32

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outside.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)

	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(key, proxy.URL)
	}

	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("REGISTRY_AUTH_FILE", "")

	cases := []struct{ name, flag, manifest string }{
		{"vulnerability", "--download-db-only", "/v2/security/vuln/manifests/2"},
		{"java", "--download-java-db-only", "/v2/security/java/manifests/1"},
	}

	var (
		requests [2]atomic.Int32
		mirrors  [2]*httptest.Server
	)
	for i, tc := range cases {
		mirrors[i] = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests[i].Add(1)

			switch r.URL.Path {
			case "/v2/":
				w.WriteHeader(http.StatusOK)
			case tc.manifest:
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				t.Errorf("unexpected %s mirror request: %s", tc.name, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(mirrors[i].Close)
	}

	var certificates bytes.Buffer
	for _, mirror := range mirrors {
		require.NoError(t, pem.Encode(&certificates, &pem.Block{Type: "CERTIFICATE", Bytes: mirror.Certificate().Raw}))
	}

	ca := filepath.Join(t.TempDir(), "mirrors.pem")
	require.NoError(t, os.WriteFile(ca, certificates.Bytes(), 0o600))
	t.Setenv("SSL_CERT_FILE", ca)

	sources, err := security.NewTrivyDBSources(security.TrivyDBOptions{
		Vulnerability: strings.TrimPrefix(mirrors[0].URL, "https://") + "/security/vuln:2",
		Java:          strings.TrimPrefix(mirrors[1].URL, "https://") + "/security/java:1",
	})
	require.NoError(t, err)

	a := trivy.New(sources)
	a.Bin = bin

	run := func(t *testing.T, flag string) string {
		t.Helper()
		t.Setenv("XDG_CACHE_HOME", t.TempDir())

		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()

		var output bytes.Buffer

		code, err := a.RunInherit(ctx, &output, &output, "image", "--skip-version-check", flag)
		require.NoError(t, err)
		require.NoError(t, ctx.Err(), output.String())
		require.NotZero(t, code, output.String())
		require.Zero(t, outside.Load(), "Trivy attempted traffic outside the local mirrors: %s", output.String())

		return output.String()
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := [2]int32{requests[0].Load(), requests[1].Load()}
			output := run(t, tc.flag)
			require.Contains(t, output, tc.manifest)
			require.Greater(t, requests[i].Load(), before[i], output)
			require.Equal(t, before[1-i], requests[1-i].Load(), "Trivy contacted the wrong mirror")
		})
	}

	t.Run("untrusted CA", func(t *testing.T) {
		emptyTrust := t.TempDir()
		t.Setenv("SSL_CERT_FILE", filepath.Join(emptyTrust, "absent.pem"))
		t.Setenv("SSL_CERT_DIR", emptyTrust)

		before := requests[0].Load()
		output := run(t, "--download-db-only")
		require.Contains(t, output, "certificate signed by unknown authority")
		require.Equal(t, before, requests[0].Load(), "untrusted mirror received an HTTP request")
	})
}
