// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
)

func TestDeleteRunArtifact_DeletesExactMatches(t *testing.T) {
	t.Parallel()

	var deleted []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/repos/diggsweden/forge-ci/actions/runs/99/artifacts":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total_count":2,"artifacts":[
				{"id": 501, "name": "unsigned-dist", "expired": false},
				{"id": 502, "name": "signed-dist", "expired": false}
			]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/repos/diggsweden/forge-ci/actions/artifacts/501":
			deleted = append(deleted, "501")

			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	prov := &github.Provider{
		ServerURL:  srv.URL,
		Repository: "diggsweden/forge-ci",
		HTTPClient: srv.Client(),
		Env: func(k string) string {
			switch k {
			case "GITHUB_TOKEN":
				return "ghs_test"
			case "GITHUB_RUN_ID":
				return "99"
			case "GITHUB_SERVER_URL":
				return srv.URL
			default:
				return ""
			}
		},
	}

	n, err := prov.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "unsigned-dist"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{"501"}, deleted)

	n, err = prov.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "absent", IgnoreMissing: true})
	require.NoError(t, err)
	require.Equal(t, 0, n)

	_, err = prov.DeleteRunArtifact(t.Context(), provider.RunArtifactDelete{Name: "absent"})
	require.ErrorIs(t, err, errs.ErrMissingInput)
}
