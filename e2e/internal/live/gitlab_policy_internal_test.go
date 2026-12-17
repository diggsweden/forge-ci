// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabPolicy_ReporterRecheckIsReadOnly(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("a", 40)
	coordinate := "policy.yml@lab/control:" + sha
	var mu sync.Mutex
	var requests []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `{"ci_config_path":%q,"ci_pipeline_variables_minimum_override_role":"no_one_allowed","ci_push_repository_for_job_token_allowed":false}`, coordinate)
		}
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	policy := Repo{ID: 43, Owner: "lab", Name: "control"}
	if err := d.PinReleasePolicy(t.Context(), Repo{ID: 42}, policy, sha); err != nil {
		t.Fatal(err)
	}
	if err := confirmPolicy(t.Context(), d.client, d.endpoint.APIBaseURL+"/projects/42", coordinate); err != nil {
		t.Fatal(err)
	}
	want := []string{"PUT /projects/42", "GET /projects/42", "POST /projects/42/protected_tags", "GET /projects/42"}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(requests, want) {
		t.Fatalf("pin and reporter recheck: got %v, want %v", requests, want)
	}
}
