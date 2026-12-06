//go:build smoke

// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main_test

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

func TestBinary_RequestRunner_DispatchesOnceWithExplicitToken(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Go's SSL_CERT_FILE support for an isolated TLS fixture")
	}
	_ = testenv.New(t)
	const token = "lender-smoke-canary"
	var calls atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Ref    string            `json:"ref"`
			Inputs map[string]string `json:"inputs"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v3/repos/acme/lender/actions/workflows/lend-runner.yml/dispatches" ||
			r.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body.Ref != "main" || len(body.Inputs) != 2 || body.Inputs["arch"] != "amd64" || body.Inputs["ttl-minutes"] != "7" {
			http.Error(w, "unexpected dispatch", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(api.Close)
	certFile := filepath.Join(t.TempDir(), "lender-ca.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certFile)
	tokenFile := filepath.Join(t.TempDir(), "lender-token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, status := runBinary(t, buildBinary(t), "platform", "request-runner",
		"--lender", "github", "--lender-repository", "acme/lender", "--lender-ref", "main",
		"--lender-api-url", api.URL+"/api/v3", "--platform", "linux/amd64", "--ttl-minutes", "7", "--token-file", tokenFile)
	if strings.Contains(stdout+stderr, token) {
		t.Fatal("runner request output disclosed its token")
	}
	if status != 0 || stderr != "" || !strings.Contains(stdout, "Dispatch accepted") ||
		!strings.Contains(stdout, "registration is not yet verified") || calls.Load() != 1 {
		t.Fatalf("runner request: exit=%d, calls=%d, stdout=%q, stderr=%q", status, calls.Load(), stdout, stderr)
	}
}
