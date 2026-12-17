// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/githubcontext"
	"github.com/google/go-github/v91/github"
)

func TestSmokeRepo_ExactVisibility(t *testing.T) {
	t.Parallel()
	repo := Repo{ID: 7, Owner: "org", Name: "app"}
	current := &github.Repository{
		ID: new(int64(7)), FullName: new("org/app"), Owner: &github.User{ID: new(int64(42))}, DefaultBranch: new("main"),
	}
	for _, tc := range []struct {
		visibility              string
		private                 *bool
		wantPublic, wantPrivate bool
	}{
		{"public", new(false), true, false},
		{"private", new(true), false, true},
		{"internal", new(false), false, false},
		{"public", new(true), false, false},
		{"private", new(false), false, false},
		{"public", nil, false, false},
		{"", new(false), false, false},
	} {
		current.Visibility, current.Private = &tc.visibility, tc.private
		if matchesSmokeRepo(current, repo, 42, true) != tc.wantPublic || matchesSmokeRepo(current, repo, 42, false) != tc.wantPrivate {
			t.Errorf("unexpected lender admission for visibility %q, private=%t", tc.visibility, current.GetPrivate())
		}
	}
}

func TestSmokeWorkflow_Registration(t *testing.T) {
	t.Parallel()
	const path = ".github/workflows/" + SmokeWorkflow
	const active = `{"id":7,"path":"` + path + `","state":"active"}`
	for _, tc := range []struct {
		name, body, stage string
		status, reads     int32
	}{
		{"delayed", active, "", 404, 2},
		{"forbidden", "private-value", "workflow-registration HTTP 403", 403, 1},
		{"wrong_path", strings.Replace(active, path, "other", 1), "workflow-identity", 200, 1},
		{"inactive", strings.Replace(active, "active", "disabled", 1), "workflow-identity", 200, 1},
		{"missing_id", strings.Replace(active, `"id":7,`, "", 1), "workflow-identity", 200, 1},
		{"missing_contents", active, "workflow-contents HTTP 404", 200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/org/app/contents/"+path, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("ref") != "head" || tc.reads == 0 {
					http.Error(w, "private-value", http.StatusNotFound)

					return
				}
				_, _ = fmt.Fprintf(w, `{"type":"file","path":%q,"size":42}`, path)
			})
			mux.HandleFunc("GET /repos/org/app/actions/workflows/"+SmokeWorkflow, func(w http.ResponseWriter, _ *http.Request) {
				if reads.Add(1) == 1 && tc.status != http.StatusOK {
					http.Error(w, "private-value", int(tc.status))

					return
				}
				_, _ = fmt.Fprint(w, tc.body)
			})
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			base := server.URL + "/"
			client, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(&base, &base))
			if err != nil {
				t.Fatal(err)
			}
			err = waitSmokeWorkflow(t.Context(), client, Repo{Owner: "org", Name: "app"}, "head")
			if reads.Load() != tc.reads || (err == nil) != (tc.stage == "") ||
				err != nil && (!strings.Contains(err.Error(), tc.stage) || strings.Contains(err.Error(), "private-value")) {
				t.Errorf("unexpected discovery result: reads=%d err=%v", reads.Load(), err)
			}
		})
	}
}

func TestSmokeDispatch_BoundedFailure(t *testing.T) {
	t.Parallel()
	driver := GitHubDriver{doc: &githubcontext.Context{Token: "inert-marker"}}
	for _, tc := range []struct{ diagnostic, want string }{
		{"read registered lender workflow: GitHub HTTP 404: validation failed", "workflow-registration HTTP 404"},
		{"lender default branch is not the reviewed commit", "branch-identity"},
		{"lender workflow does not match the reviewed bytes", "workflow-integrity"},
		{"request private-value has no exact run receipt; reconcile before retrying: dispatch fixed workflow: context deadline exceeded", "dispatch-unconfirmed timeout"},
		{"write receipt for run 123", "receipt-write"},
		{"private-value GitHub HTTP 4049:", "unknown"},
	} {
		dir := t.TempDir()
		binary := filepath.Join(dir, "fixture")
		script := "#!/bin/sh\necho called >> calls\necho '" + tc.diagnostic + ": private-value' >&2\nexit 1\n"
		if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		out, err := driver.hostedCLI(t.Context(), binary, dir, "dispatch")
		want := "hosted dispatch: exit status 1, stage=" + tc.want + ": " + ErrVerification.Error()
		if out != nil || err == nil || err.Error() != want {
			t.Errorf("expected only the safe classification %q", want)
		}
		if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != "called\n" {
			t.Fatal("expected exactly one CLI invocation")
		}
	}
}

func TestSmokeFetch_BoundedFailure(t *testing.T) {
	t.Parallel()
	driver := GitHubDriver{doc: &githubcontext.Context{Token: "inert-marker"}}
	for _, tc := range []struct{ name, script, want string }{
		{"job", `echo 'run did not return one successful job on the expected hosted target: private-value' >&2`, "stage=job-verification"},
		{"artifact", `echo 'GitHub did not return an approved HTTPS artifact location: private-value' >&2`, "stage=download-location"},
		{"unknown", `echo 'private-value' >&2`, "stage=unknown"},
		{"echoed_input", `echo 'inert-marker' >&2`, "credential in hosted fetch output"},
		{"large_stdout", `printf '%20000s' x`, "output exceeded"},
		{"large_stderr", `printf '%20000s' x >&2`, "output exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "fixture")
			if err := os.WriteFile(binary, []byte("#!/bin/sh\necho private-value\n"+tc.script+"\nexit 1\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			out, err := driver.FetchSmoke(t.Context(), binary, dir)
			if out != nil || err == nil || !strings.Contains(err.Error(), tc.want) || len(err.Error()) > 160 ||
				strings.Contains(err.Error(), "private-value") || strings.Contains(err.Error(), "inert-marker") {
				t.Fatal("expected a bounded failure containing only the safe classification", tc.want)
			}
		})
	}
}

func TestSmokeLists_FailedJobAndArtifact(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/org/app/actions/runs/7/attempts/1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":11,"run_id":7,"run_attempt":1,"head_sha":"head",
			"status":"completed","conclusion":"failure","name":"private-value","runner_group_name":"private-value","labels":["private-value"]}]}`)
	})
	mux.HandleFunc("GET /repos/org/app/actions/runs/7/artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"total_count":1,"artifacts":[{"id":12,"name":"hosted-smoke-nonce","size_in_bytes":123,
			"expired":false,"digest":"sha256:private-value","archive_download_url":"private-value"}]}`)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	base := server.URL + "/"
	client, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(&base, &base))
	if err != nil {
		t.Fatal(err)
	}
	got := smokeLists(t.Context(), client.Actions, Repo{Owner: "org", Name: "app"}, 7, "head", "nonce", "ubuntu-latest")
	const want = "jobs=1 job_id=11 terminal_match=true job_success=false name_match=false hosted_group=false label_match=false " +
		"artifacts=1 artifact_id=12 artifact_name_match=true bytes=123 unexpired=true sha256_present=true"
	if got != want {
		t.Errorf("unexpected diagnostic: %s", got)
	}
	if got := smokeLists(t.Context(), client.Actions, Repo{Owner: "org", Name: "app"}, 8, "head", "nonce", "ubuntu-latest"); got != "jobs=unavailable artifacts=unavailable" {
		t.Errorf("missing lists reported as observed: %s", got)
	}
}
