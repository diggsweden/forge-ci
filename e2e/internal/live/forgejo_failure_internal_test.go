// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoRuntimeSmokeStep(t *testing.T) {
	job := forgeJob{Steps: json.RawMessage(`[
		{"index":0,"name":"Check the installed CLI for smoke-test diagnostics","status":"failure"},
		{"index":1,"name":"forge-ci platform checkout --object-format sha1 --depth 1; echo private","status":"failure"},
		{"index":3,"name":"Record the digest that passed native smoke checks","status":"failure"}]`)}
	const want = "failed step index 0 (CLI checksum), failed step index 1, failed step index 3 (smoke receipt)"
	if job.failedStep(runtimeSmokeStep) != want {
		t.Fatal("expected only exact smoke step classifications")
	}
}

func TestForgejoRuntimeSmokePermissions(t *testing.T) {
	const heading = "World-writable directories without the sticky bit:\n"
	for body, want := range map[string]string{
		heading + "2026-01-02T03:04:05Z /shared":       sharedRootFailure,
		heading + "/shared/private":                    directoryFailure,
		heading + "/other\n/shared":                    directoryFailure,
		heading + "\n/shared":                          directoryFailure,
		heading + "/shared\nInvalid source Go version": "failed step unknown",
		heading + "/shared\n" + heading + "/other":     "failed step unknown",
		"+ echo " + heading + "/shared":                "failed step unknown",
		"/shared":                                      "failed step unknown",
	} {
		if got := runtimeSmokeTrace(body); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	const trace = "Group- or world-writable toolchain files:\n/opt/private"
	if got := runtimeSmokeTrace(trace); got != "writable toolchain files" {
		t.Fatalf("unexpected toolchain marker: %s", got)
	}
	if got := runtimeSmokeTrace(trace + "\n" + heading + "/shared"); got != "failed step unknown" {
		t.Fatal("conflicting permission failures should not identify a single cause")
	}
}

func TestForgejoRuntimeSmokeFailureMarkers(t *testing.T) {
	mux := http.NewServeMux()
	const path = "/repos/org/app/actions"
	mux.HandleFunc("GET "+path+"/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[{"id":7,"commit_sha":"abc","workflow_id":"runtime.yml",
			"event":"push","trigger_event":"push","status":"failure"}]}`)
	})
	mux.HandleFunc("GET "+path+"/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[
			{"id":1,"run_id":7,"attempt":1,"task_id":11,"status":"failure","name":"Check: runtime smoke (base, amd64)",
			 "steps":[{"index":0,"name":"Check the installed CLI for smoke-test diagnostics","status":"success"},
			          {"index":1,"name":"forge-ci platform checkout --object-format sha1 --depth 1","status":"failure"},
			          {"index":2,"name":"Exercise the native runtime toolchain","status":"skipped"}]},
			{"id":2,"run_id":7,"attempt":1,"task_id":12,"status":"failure","name":"Check: runtime smoke (amd64, go)",
			 "steps":[{"index":2,"name":"Exercise the native runtime toolchain","status":"failure"},
			          {"index":3,"name":"Checkout repository","status":"failure"}]},
			{"id":3,"run_id":7,"attempt":1,"task_id":13,"status":"failure","name":"Check: runtime smoke (java, amd64)",
			 "steps":[{"index":-1,"status":"failure"},{"status":"failure"}]},
			{"id":4,"run_id":7,"attempt":1,"task_id":14,"status":"failure","name":"Check: runtime smoke (rust, amd64)"},
			{"id":5,"run_id":7,"attempt":1,"task_id":15,"status":"success","name":"Check: runtime smoke (node, amd64)"},
			{"id":6,"run_id":7,"attempt":1,"task_id":0,"status":"failure","name":"Check: runtime smoke (full, amd64)"},
			{"id":7,"run_id":8,"attempt":1,"task_id":17,"status":"failure","name":"Check: runtime smoke (android, amd64)"},
			{"id":8,"run_id":7,"attempt":1,"task_id":18,"status":"failure","name":"Build: runtime candidate (base, amd64)",
			 "steps":[{"index":1,"name":"Exercise the native runtime toolchain","status":"failure"}]}]`)
	})
	mux.HandleFunc("GET "+path+"/jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "3":
			_, _ = fmt.Fprintln(w, "2026-01-02T03:04:05Z World-writable directories without the sticky bit:\n/private\nHTTP 401")
		case "4":
			http.Error(w, "private", http.StatusNotFound)
		case "8":
			_, _ = fmt.Fprintln(w, "Invalid source Go version")
		default:
			t.Error("unexpected trace request")
		}
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	run, err := d.WaitForRun(t.Context(), Repo{Owner: "org", Name: "app"}, Trigger{Kind: TriggerPush, Workflow: "runtime.yml", HeadSHA: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	const want = "job 1: runtime smoke: failed step index 1 (checkout)\n" +
		"job 2: runtime smoke: failed step index 2 (native toolchain), failed step index 3\n" +
		"job 3: runtime smoke: world-writable directory without sticky bit\njob 4: runtime smoke: trace unavailable\n" +
		"job 8 known trace markers: Build: runtime candidate"
	if run.FailureMarkers() != want || run.Details != "--- job Build: runtime candidate (base, amd64) (failure) ---\nInvalid source Go version\n\n" {
		t.Fatal("expected scoped smoke diagnostics and ordinary build log only")
	}
}

func TestForgejoRuntimeSmokeTraceMarker(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"/usr/local/bin/forge-ci: FAILED", "CLI checksum failed"},
		{"Error: init sha1 repository in /private: https://private", "checkout failed"},
		{"Invalid source Go version", "Go toolchain failed"},
		{"echo 'Invalid source Go version'\n+ echo /usr/local/bin/forge-ci: FAILED\nHTTP 401", "failed step unknown"},
		{"Invalid source Go version\n/usr/local/bin/forge-ci: FAILED", "failed step unknown"},
		{"✗ Markdown linting failed\nExercise the native runtime toolchain", "failed step unknown"},
	} {
		if got := runtimeSmokeTrace(tc.body); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
