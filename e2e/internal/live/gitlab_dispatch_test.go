// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabDispatch_Interrupted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"cancel_accepted", http.StatusOK},
		{"cancel_refused", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			mux := http.NewServeMux()
			mux.HandleFunc("POST /projects/42/pipeline", func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["ref"] != "main" {
					t.Error("snapshot must dispatch main without variables")
				}
				_, _ = fmt.Fprint(w, `{"id":7,"source":"api","ref":"main","sha":"abc","status":"pending"}`)
			})
			mux.HandleFunc("GET /projects/42/pipelines/7", func(w http.ResponseWriter, _ *http.Request) {
				// Interrupt the in-flight poll. Only a detached request can reach /cancel.
				interrupt()
				_, _ = fmt.Fprint(w, `{"id":7,"source":"api","ref":"main","sha":"abc","status":"running"}`)
			})
			var cancels atomic.Int32
			mux.HandleFunc("POST /projects/42/pipelines/7/cancel", func(w http.ResponseWriter, _ *http.Request) {
				cancels.Add(1)
				w.WriteHeader(tc.status)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			_, err := d.requestMain(ctx, Repo{ID: 42}, "abc", nil)
			if cancels.Load() != 1 || !errors.Is(err, context.Canceled) {
				t.Fatalf("want one cancellation and original interruption, got %d cancellations: %v", cancels.Load(), err)
			}
			if errors.Is(err, ErrHTTPStatus) != (tc.status == http.StatusForbidden) {
				t.Fatalf("unexpected cancellation result for HTTP %d: %v", tc.status, err)
			}
		})
	}
}

func TestGitLabDispatch_IdentityMismatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source, ref, sha string
		id                     int
	}{
		{"pipeline", "api", "main", "abc", 8},
		{"source", "push", "main", "abc", 7},
		{"ref", "api", "other", "abc", 7},
		{"commit", "api", "main", "def", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /projects/42/pipeline", func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Variables []map[string]string `json:"variables"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Variables) != 1 || body.Variables[0]["value"] != "fixture" {
					t.Error("self-build lost its pipeline input")
				}
				_, _ = fmt.Fprint(w, `{"id":7,"source":"api","ref":"main","sha":"abc","status":"running"}`)
			})
			mux.HandleFunc("GET /projects/42/pipelines/7", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"id":%d,"source":%q,"ref":%q,"sha":%q,"status":"success"}`, tc.id, tc.source, tc.ref, tc.sha)
			})
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected request after identity mismatch: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			run, err := d.requestMain(t.Context(), Repo{ID: 42}, "abc", []map[string]string{{"key": "FORGE_CI_SELF_BUILD_IMAGE", "value": "fixture"}})
			if !errors.Is(err, ErrVerification) || run.Succeeded() {
				t.Fatalf("expected refusal of mismatched pipeline, got status %q: %v", run.Status, err)
			}
		})
	}
}
