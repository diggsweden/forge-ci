// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestBranchHead_ResolvesFullCommitSHA(t *testing.T) {
	t.Parallel()

	const wantSHA = "0123456789abcdef0123456789abcdef01234567"

	var gotPath, gotAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"main","commit":{"sha":"` + wantSHA + `"}}`))
	}))
	t.Cleanup(srv.Close)

	p := &Provider{
		ServerURL:       "https://github.com",
		APIBaseOverride: srv.URL,
		HTTPClient:      srv.Client(),
		Env: func(k string) string {
			if k == "GITHUB_TOKEN" {
				return "ghs_test_token"
			}

			return ""
		},
	}

	got, err := p.BranchHead(t.Context(), "https://github.com", "diggsweden/forge-ci", "main")
	if err != nil {
		t.Fatalf("BranchHead() error = %v", err)
	}

	if got != wantSHA {
		t.Fatalf("BranchHead() = %q, want %q", got, wantSHA)
	}

	if gotPath != "/repos/diggsweden/forge-ci/branches/main" {
		t.Fatalf("request path = %q, want /repos/diggsweden/forge-ci/branches/main", gotPath)
	}

	if gotAuth != "Bearer ghs_test_token" {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
}

func TestBranchHead_RefusesForeignServerAndMalformedReply(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"main","commit":{"sha":"not-a-sha"}}`))
	}))
	t.Cleanup(srv.Close)

	p := &Provider{
		ServerURL:       "https://github.com",
		APIBaseOverride: srv.URL,
		HTTPClient:      srv.Client(),
	}

	if _, err := p.BranchHead(t.Context(), "https://other.example", "diggsweden/forge-ci", "main"); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("foreign server error = %v, want ErrValidation", err)
	}

	if _, err := p.BranchHead(t.Context(), "https://github.com", "diggsweden/forge-ci", "main"); !errors.Is(err, errs.ErrMalformedInput) {
		t.Fatalf("malformed SHA error = %v, want ErrMalformedInput", err)
	}
}
