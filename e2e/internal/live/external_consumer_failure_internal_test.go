// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"net/http"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoConsumerFailureMarkers(t *testing.T) {
	mux := http.NewServeMux()
	const path = "/repos/org/app/actions"
	mux.HandleFunc("GET "+path+"/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[{"id":7,"commit_sha":"abc","workflow_id":"pr.yml",
			"event":"pull_request","trigger_event":"pull_request","status":"failure"}]}`)
	})
	mux.HandleFunc("GET "+path+"/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[
			{"id":1,"run_id":7,"attempt":1,"task_id":11,"runs_on":["lab"],"status":"success"},
			{"id":2,"run_id":7,"attempt":1,"task_id":12,"runs_on":["lab"],"status":"failure","name":"private",
			 "steps":[{"index":0,"name":"Checkout repository","status":"failure"},
			          {"index":1,"name":"Lint project documentation","status":"skipped"}]},
			{"id":3,"run_id":7,"attempt":1,"task_id":13,"runs_on":["lab"],"status":"failure",
			 "steps":[{"index":0,"name":"Checkout repository","status":"success"},
			          {"index":1,"name":"Lint project documentation","status":"failure"},
			          {"index":2,"name":"private/path","status":"failure"}]},
			{"id":4,"run_id":7,"attempt":1,"task_id":14,"runs_on":["lab"],"status":"failure","name":"Nanolinter private"}]`)
	})
	mux.HandleFunc("GET "+path+"/jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "4" || r.URL.Query().Get("attempt") != "1" {
			t.Error("unexpected trace request")
		}
		_, _ = fmt.Fprintln(w, "private.md:1:3: warning: private value\n2026-01-02T03:04:05Z ✗ Markdown linting failed")
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	repo := Repo{Owner: "org", Name: "app"}
	run, err := d.WaitForRun(t.Context(), repo, ExternalConsumer{Workflow: "pr.yml", Head: "abc"}.Trigger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.ConsumerJobs(t.Context(), repo, &run, []string{"lab"}); err != nil {
		t.Fatal(err)
	}
	const want = "job 2: failed step index 0 (checkout/bootstrap)\n" +
		"job 3: failed step index 1 (documentation lint), failed step index 2\njob 4: nanolinter markdown failed"
	if run.FailureMarkers() != want || run.Details != "" {
		t.Fatal("expected only scoped coordinates and static consumer failure markers")
	}
}

func TestConsumerTraceMarker(t *testing.T) {
	const bootstrap = "ERROR: cannot download the forge-ci binary (curl exit 22): https://private"
	for _, tc := range []struct{ body, want string }{
		{bootstrap, "forge-ci bootstrap failed"},
		{"Error: probe base branch: private value", "checkout failed"},
		{"nanolinter lint markdown\necho '✗ Markdown linting failed'\n+ echo " + bootstrap, "failed step unknown"},
		{bootstrap + "\n✗ Markdown linting failed", "failed step unknown"},
		{"private.md: ✗ Markdown linting failed\nHTTP 404", "failed step unknown"},
	} {
		if got := consumerTrace(tc.body); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
