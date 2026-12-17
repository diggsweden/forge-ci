// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCommentLintMarkers(t *testing.T) {
	t.Parallel()
	layer := PublishedLayer{WebBaseURL: "https://lab.invalid:8443", OwnerRepo: "ci/sub/engine"}
	repo := Repo{Owner: "team", Name: "app"}
	const prefix = "2026-01-02T03:04:05.123Z 01E \x1b[31mfatal: could not read Username for '"
	for _, tc := range []struct{ target, want string }{
		{"https://lab.invalid:8443/ci/sub/engine.git", "username-engine"},
		{"https://lab.invalid:8443/team/app.git/", "username-consumer"},
		{"https://lab.invalid:8443", "username-host-only"},
		{"https://lab.invalid/team/app.git", "username-unknown"},
		{"https://other.invalid:8443/team/app.git", "username-unknown"},
		{"https://lab.invalid:8443/team/app.git.extra", "username-unknown"},
		{"https://lab.invalid:8443/team/app.git?token=canary", "username-unknown"},
		{"https://user:canary@lab.invalid:8443/ci/sub/engine.git", "username-unknown"},
	} {
		trace := prefix + tc.target + "': terminal prompts disabled\x1b[0m\r\n"
		if got := commentLintMarkers(trace+trace+"canary", layer, repo); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	for trace, want := range map[string]string{
		"canary https://lab.invalid:8443/team/app.git":                     "no known markers",
		prefix + "https://lab.invalid:8443/team/app.git":                   "username-unknown",
		"cannot fetch the merge request's target branch canary":            "target-fetch-failed",
		"ERROR: cannot download the forge-ci binary (curl exit 1): canary": "forge-ci bootstrap failed",
		"nanolinter gate failed — canary":                                  "lint-gate-failed",
	} {
		if got := commentLintMarkers(trace, layer, repo); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestResultsCommentFailedLint(t *testing.T) {
	t.Parallel()
	lint := strings.ReplaceAll(mrJob(8, "nanolinter", "failed"), `["lab"]`, `[]`)
	report := mrJob(9, "PR check results", "failed")
	for _, tc := range []struct {
		name, job, want string
		status          int
	}{
		{"failed", lint, "nanolinter job 8: runner-checkout, runner-script, username-host-only, exit-128: ", 200},
		{"unavailable", lint, "nanolinter job 8: trace unavailable: ", 403},
		{"wrong pipeline", strings.Replace(lint, `"id":7`, `"id":6`, 1), "", 0},
		{"wrong commit", strings.ReplaceAll(lint, "abc", "def"), "", 0},
		{"wrong route", mrJob(8, "nanolinter", "failed"), "", 0},
		{"duplicate", lint + "," + lint, "", 0},
		{"same ID as Reporter", strings.Replace(lint, `"id":8`, `"id":9`, 1), "", 0},
		{"optional", strings.Replace(lint, `"id":8`, `"id":8,"allow_failure":true`, 1), "", 0},
		{"passed", strings.Replace(lint, "failed", "success", 1), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := seedTransport(func(req *http.Request) (*http.Response, error) {
				status, body := 200, "["+report+","+tc.job+"]"
				if req.URL.Path != "/projects/42/pipelines/7/jobs" {
					if tc.status == 0 || req.URL.Path != "/projects/42/jobs/8/trace" {
						t.Fatal("unexpected trace request")
					}
					status = tc.status
					body = "Getting source from Git repository\nExecuting \"step_script\" stage of the job script\n" +
						"fatal: could not read Username for 'https://lab.invalid': canary\nERROR: Job failed: exit code 128\n"
				}

				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			driver := GitLabDriver{labDriver{client: testAPI{&http.Client{Transport: transport}}}}
			driver.endpoint.APIBaseURL = "https://canary.invalid"
			run := RunResult{ID: "7", HeadSHA: "abc", Repo: Repo{ID: 42}}
			_, err := driver.ResultsComment(t.Context(), run, PublishedLayer{WebBaseURL: "https://lab.invalid"}, 1, 0)
			if !errors.Is(err, ErrVerification) || err.Error() != tc.want+ErrVerification.Error() {
				t.Fatalf("unexpected verification diagnostic: %v", err)
			}
		})
	}
}
