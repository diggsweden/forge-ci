// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func mrJob(id int, name, status string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"runner":{"id":12},"tag_list":["lab"]}`, id, name, status)
}

func mrJobAPI(t *testing.T, jobs string, traces map[string]string) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include_retried") != "true" || r.URL.Query().Get("per_page") != "100" {
			t.Error("incomplete job inventory requested")
		}
		_, _ = fmt.Fprint(w, "["+jobs+"]")
	})
	for id, trace := range traces {
		mux.HandleFunc("GET /projects/42/jobs/"+id+"/trace", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, trace)
		})
	}

	return mux
}

func TestGitLabQualityGate_CheckAndRefs(t *testing.T) {
	t.Parallel()
	const finding = "controlled finding"
	profile := mrJob(8, "Restricted job profile", "success")
	passed := mrJob(9, "check", "success")
	failed := mrJob(9, "check", "failed")
	for _, tc := range []struct {
		name, check, reason, trace, base string
		wantErr                          bool
	}{
		{"pass", passed, "", "", "parent", false},
		{"refusal", failed, finding, finding, "parent", false},
		{"skipped", mrJob(9, "check", "skipped"), "", "", "parent", true},
		{"wrong_job", mrJob(9, "other", "success"), "", "", "parent", true},
		{"finding_only_in_sibling", failed, finding, "unrelated", "parent", true},
		{"base_moved_after_refusal", failed, finding, finding, "other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := mrJobAPI(t, profile+","+tc.check, map[string]string{"8": finding, "9": tc.trace})
			mux.HandleFunc("GET /projects/42/repository/commits/abc", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"id":"abc","parent_ids":["parent"]}`)
			})
			mux.HandleFunc("GET /projects/42/repository/branches", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `[{"name":"main","commit":{"id":%q}},{"name":"feature","commit":{"id":"abc"}}]`, tc.base)
			})
			for _, path := range []string{"repository/tags", "releases"} {
				mux.HandleFunc("GET /projects/42/"+path, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = fmt.Fprint(w, `[]`)
				})
			}
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			run := RunResult{ID: "7", HeadSHA: "abc", Repo: Repo{ID: 42}, Details: finding}
			pr := Trigger{Kind: TriggerPR, BaseBranch: "main", Branch: "feature"}
			err := d.VerifyQualityGate(t.Context(), run, pr, []string{"lab"}, tc.reason)
			if tc.wantErr && !errors.Is(err, ErrVerification) || !tc.wantErr && err != nil {
				t.Fatalf("want verification failure=%t, got %v", tc.wantErr, err)
			}
		})
	}
}
