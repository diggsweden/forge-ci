// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v91/github"
)

func TestGitHubVariable_ReportsUpdateFailure(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/org/app/actions/variables", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	mux.HandleFunc("PATCH /repos/org/app/actions/variables/IMAGE", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	api := fixtureGitHub(t, mux).Actions
	err := setGitHubVariable(t.Context(), api, Repo{Owner: "org", Name: "app"}, "IMAGE", "fixture")
	var failure *github.ErrorResponse
	if !errors.As(err, &failure) || failure.Response.StatusCode != http.StatusForbidden {
		t.Fatalf("expected the update denial, got %v", err)
	}
}

func TestPollGitHubWorkflow_RunInventory(t *testing.T) {
	t.Parallel()
	repo := Repo{Owner: "org", Name: "app", ID: 42}
	trigger := Trigger{Workflow: "pr.yml", Kind: TriggerPR, Branch: "feature", HeadSHA: "head"}
	for _, tc := range []struct {
		name  string
		count int
		next  bool
	}{
		{"complete", 1, false},
		{"next page despite matching count", 1, true},
		{"missing run", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/org/app/actions/workflows/pr.yml/runs", func(w http.ResponseWriter, _ *http.Request) {
				if tc.next {
					w.Header().Set("Link", `<?page=2>; rel="next"`)
				}
				_, _ = fmt.Fprintf(w, `{"total_count":%d,"workflow_runs":[{
					"id":7,"repository":{"id":42},"run_attempt":1,"status":"completed","conclusion":"success",
					"path":".github/workflows/pr.yml","event":"pull_request","head_branch":"feature","head_sha":"head"
				}]}`, tc.count)
			})
			run, err := pollGitHubWorkflow(t.Context(), fixtureGitHub(t, mux).Actions, repo, trigger)
			if tc.name == "complete" {
				if err != nil || run.ID != "7" {
					t.Fatalf("expected original run, got %v: %v", run, err)
				}
			} else if !errors.Is(err, ErrVerification) {
				t.Fatalf("expected incomplete inventory refusal, got %v", err)
			}
		})
	}
}

func TestRunInventory_RejectsNextPageDespiteMatchingCount(t *testing.T) {
	t.Parallel()
	run := RunResult{Repo: Repo{Owner: "org", Name: "app"}, ID: "7", HeadSHA: "head"}
	for _, page := range []string{"complete", "jobs", "artifacts"} {
		t.Run(page, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/org/app/actions/runs/7/{list}", func(w http.ResponseWriter, r *http.Request) {
				if r.PathValue("list") == page {
					w.Header().Set("Link", `<?page=2>; rel="next"`)
				}
				if r.PathValue("list") == "jobs" {
					_, _ = fmt.Fprint(w, `{"total_count":1,"jobs":[{"run_id":7,"run_attempt":1,"head_sha":"head","status":"completed","conclusion":"success"}]}`)

					return
				}
				_, _ = fmt.Fprint(w, `{"total_count":1,"artifacts":[{"id":12}]}`)
			})
			jobs, items, err := runInventory(t.Context(), fixtureGitHub(t, mux).Actions, run)
			if page == "complete" {
				if err != nil || len(jobs) != 1 || len(items) != 1 {
					t.Fatalf("expected complete inventory: %v", err)
				}
			} else if !errors.Is(err, ErrVerification) {
				t.Fatalf("expected refusal of paginated %s: %v", page, err)
			}
		})
	}
}

func TestSARIFInventory_RejectsPartialReadback(t *testing.T) {
	t.Parallel()
	for _, page := range []string{"complete", "analyses", "alerts"} {
		t.Run(page, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/org/app/code-scanning/{list}", func(w http.ResponseWriter, r *http.Request) {
				if r.PathValue("list") == page {
					w.Header().Set("Link", `<?page=2>; rel="next"`)
				}
				_, _ = fmt.Fprint(w, `[{"id":1,"number":1}]`)
			})
			api := fixtureGitHub(t, mux).CodeScanning
			analyses, alerts, err := sarifInventory(t.Context(), api, Repo{Owner: "org", Name: "app"}, "refs/heads/main")
			if page == "complete" {
				if err != nil || len(analyses) != 1 || len(alerts) != 1 {
					t.Fatalf("expected complete SARIF inventory: %v", err)
				}
			} else if !errors.Is(err, ErrVerification) {
				t.Fatalf("expected refusal of paginated %s: %v", page, err)
			}
		})
	}
}

func TestGitHubFailedSteps(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/org/app/actions/runs/7/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprint(w, `{"jobs":[
				{"id":13,"name":"private / PR check results","conclusion":"failure","check_run_url":"https://api.github.com/repos/org/app/check-runs/83"},
				{"id":14,"name":"private","conclusion":"failure","check_run_url":"https://api.github.com/repos/org/other/check-runs/84"}
			]}`)

			return
		}
		w.Header().Set("Link", `<?page=2>; rel="next"`)
		_, _ = fmt.Fprint(w, `{"jobs":[
			{"id":10,"name":"private","conclusion":"success","check_run_url":"https://api.github.com/repos/org/app/check-runs/80"},
			{"id":11,"name":"Build android-library","conclusion":"failure","check_run_url":"https://api.github.com/repos/org/app/check-runs/81","steps":[
				{"number":1,"name":"private setup","conclusion":"success"},
				{"number":3,"name":"Test and build the reviewed source","conclusion":"failure"}]},
			{"id":12,"name":"private / Nanolinter / Nanolinter","conclusion":"failure","steps":[
				{"number":5,"name":"private refusal\njob 999","conclusion":"failure"},
				{"number":6,"name":"Run Nanolinter quality plan","conclusion":"failure"}]}
		]}`)
	})
	mux.HandleFunc("GET /repos/org/app/check-runs/81/annotations", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"title":"private: Execution failed for task :lib:lintRelease","message":"Lint found errors: private"},
			{"message":"Lint found errors: private","path":"private","raw_details":"SDK location not found"}]`)
	})
	mux.HandleFunc("GET /repos/org/app/check-runs/83/annotations", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private Android resource linking failed", http.StatusForbidden)
	})
	mux.HandleFunc("/", func(_ http.ResponseWriter, _ *http.Request) { t.Error("unexpected GitHub request") })
	api := fixtureGitHub(t, mux)
	run := RunResult{Conclusion: conclusionFailure}
	run.Details, run.jobMarkers = failedGitHubSteps(t.Context(), api.Actions, api.Checks, Repo{Owner: "org", Name: "app"}, 7)
	if !run.RejectedFor("private refusal") || run.RejectedFor("Lint found errors") || run.RejectedFor("private setup") {
		t.Fatal("expected only failed step names as rejection evidence")
	}
	const want = `job 11 Build android-library; step 3 Test and build the reviewed source; Execution failed for task; Lint found errors
job 12 Nanolinter; step 5; step 6 Nanolinter
job 13 PR check results
job 14`
	if got := run.FailureMarkers(); got != want {
		t.Fatalf("unexpected failure markers: %q", got)
	}
}

func fixtureGitHub(t *testing.T, mux *http.ServeMux) *github.Client {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	base := server.URL + "/"
	client, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(&base, &base))
	if err != nil {
		t.Fatal(err)
	}

	return client
}
