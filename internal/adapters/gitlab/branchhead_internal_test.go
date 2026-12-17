// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlab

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

	var gotPath, gotToken string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()

		gotToken = r.Header.Get(headerPrivateToken)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + wantSHA + `"}`))
	}))
	t.Cleanup(srv.Close)

	p := &Provider{
		ServerURL:  srv.URL,
		HTTPClient: srv.Client(),
		Env: func(k string) string {
			if k == "GITLAB_TOKEN" {
				return "glpat-test-token"
			}

			return ""
		},
	}

	got, err := p.BranchHead(t.Context(), srv.URL, "group/sub/forge-ci", "main")
	if err != nil {
		t.Fatalf("BranchHead() error = %v", err)
	}

	if got != wantSHA {
		t.Fatalf("BranchHead() = %q, want %q", got, wantSHA)
	}

	if gotPath != "/api/v4/projects/group%2Fsub%2Fforge-ci/repository/commits/refs%2Fheads%2Fmain?stats=false" {
		t.Fatalf("request path = %q", gotPath)
	}

	if gotToken != "glpat-test-token" {
		t.Fatalf("PRIVATE-TOKEN = %q, want glpat-test-token", gotToken)
	}
}

func TestBranchHead_JobTokenResolvesOnlyTheNamedBranch(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("JOB-TOKEN") != "job" || r.Header.Get(headerPrivateToken) != "" {
			t.Error("expected a job-token-only GET")
		}

		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fproject/repository/commits/refs%2Fheads%2Frelease%2Fv1.0" {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write([]byte(`{"id":"` + sha + `"}`))
	}))
	t.Cleanup(srv.Close)

	p := &Provider{ServerURL: srv.URL, HTTPClient: srv.Client(), Env: func(key string) string {
		if key == "CI_JOB_TOKEN" {
			return "job"
		}

		return ""
	}}

	got, err := p.BranchHead(t.Context(), srv.URL, "group/project", "release/v1.0")
	if err != nil || got != sha {
		t.Fatalf("BranchHead() = %q, %v", got, err)
	}

	if _, err := p.BranchHead(t.Context(), srv.URL, "group/project", "missing"); err == nil {
		t.Fatal("accepted a missing branch")
	}
}

func TestBranchHead_RefusesForeignServerAndMalformedReply(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"short"}`))
	}))
	t.Cleanup(srv.Close)

	p := &Provider{
		ServerURL:  srv.URL,
		HTTPClient: srv.Client(),
	}

	if _, err := p.BranchHead(t.Context(), "https://other.example", "group/forge-ci", "main"); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("foreign server error = %v, want ErrValidation", err)
	}

	if _, err := p.BranchHead(t.Context(), srv.URL, "group/forge-ci", "main"); !errors.Is(err, errs.ErrMalformedInput) {
		t.Fatalf("malformed SHA error = %v, want ErrMalformedInput", err)
	}
}
