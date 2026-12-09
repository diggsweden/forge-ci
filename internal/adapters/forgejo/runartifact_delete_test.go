// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package forgejo_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/forgejo"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
)

func TestDeleteRunArtifact_DeletesExactMatchesAndSkipsExpired(t *testing.T) {
	t.Parallel()

	var (
		mu      sync.Mutex
		deleted []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "token test-tok", r.Header.Get("Authorization"))

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/itiquette/forge-ci/actions/runs/42/artifacts":
			require.Equal(t, "runtime-layouts-base-amd64", r.URL.Query().Get("name"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id": 101, "name": "runtime-layouts-base-amd64", "expired": false},
				{"id": 102, "name": "runtime-layouts-base-amd64", "expired": true},
				{"id": 103, "name": "runtime-layouts-base-arm64", "expired": false},
				{"id": 104, "name": "runtime-layouts-base-amd64", "expired": false}
			]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/repos/itiquette/forge-ci/actions/artifacts/101":
			mu.Lock()
			deleted = append(deleted, "101")
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/repos/itiquette/forge-ci/actions/artifacts/104":
			mu.Lock()
			deleted = append(deleted, "104")
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	p := &forgejo.Provider{
		ServerURL:  srv.URL,
		Repository: "itiquette/forge-ci",
		HTTPClient: srv.Client(),
		Env: func(k string) string {
			switch k {
			case "FORGEJO_TOKEN":
				return "test-tok"
			case "FORGEJO_RUN_ID":
				return "42"
			case "FORGEJO_SERVER_URL":
				return srv.URL
			default:
				return ""
			}
		},
	}

	n, err := p.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "runtime-layouts-base-amd64"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{"101", "104"}, deleted)
}

func TestDeleteRunArtifact_WrappedResponseAndIgnoreMissing(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"artifacts":[]}`))
	}))
	defer srv.Close()

	p := &forgejo.Provider{
		ServerURL:  srv.URL,
		Repository: "itiquette/forge-ci",
		HTTPClient: srv.Client(),
		Env: func(k string) string {
			switch k {
			case "FORGEJO_TOKEN":
				return "test-tok"
			case "FORGEJO_RUN_ID":
				return "7"
			case "FORGEJO_SERVER_URL":
				return srv.URL
			default:
				return ""
			}
		},
	}

	n, err := p.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "missing", IgnoreMissing: true})
	require.NoError(t, err)
	require.Equal(t, 0, n)

	_, err = p.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "missing"})
	require.ErrorIs(t, err, errs.ErrMissingInput)
}
