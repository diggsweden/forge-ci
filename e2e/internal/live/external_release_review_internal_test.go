// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestExternalRelease_ReviewAdmission(t *testing.T) {
	const scoped = `{"data":{"project":{"fullPath":"lab/app","ciVariables":{"pageInfo":{"hasNextPage":false},"nodes":[
	{"key":"COSIGN_PUBLIC_KEY","protected":true,"environmentScope":"*"},
	{"key":"RELEASE_TOKEN","protected":true,"environmentScope":"release/publish"}]}}}}`
	for _, tc := range []struct {
		name, response string
		wantErr        error
	}{
		{"protected", scoped, nil},
		{"wrong_project", strings.Replace(scoped, "lab/app", "lab/other", 1), ErrVerification},
		{"global", strings.Replace(scoped, "release/publish", "*", 1), ErrVerification},
		{"comment_scope", strings.Replace(scoped, "release/publish", "pr/comment", 1), ErrVerification},
		{"unprotected", strings.ReplaceAll(scoped, "true", "false"), ErrVerification},
		{"truncated", strings.Replace(scoped, "false", "true", 1), ErrVerification},
		{"unavailable", `{"errors":[{}]}`, ErrVerification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/graphql", func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Query     string            `json:"query"`
					Variables map[string]string `json:"variables"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Variables["path"] != "lab/app" || strings.Contains(strings.ToLower(request.Query), "value") {
					t.Error("expected only variable metadata for the exact scratch project")
				}
				_, _ = fmt.Fprint(w, tc.response)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			d.endpoint.WebBaseURL = d.endpoint.APIBaseURL
			if err := d.verifyReleaseScopes(t.Context(), Repo{Owner: "lab", Name: "app"}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v want %v", err, tc.wantErr)
			}
		})
	}
}
