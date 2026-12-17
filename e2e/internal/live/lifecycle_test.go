// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabBuildahDelivery(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ordinary, tags []string
		runner, before int64
		wantOK         bool
	}{
		{"ordinary", []string{"ordinary"}, []string{"ordinary"}, 7, 12, true},
		{"privileged assignment", []string{"ordinary"}, []string{"ordinary"}, 12, 12, false},
		{"missing registration", []string{"ordinary"}, []string{"ordinary"}, 7, 0, false},
		{"extra tag", []string{"ordinary"}, []string{"ordinary", "extra"}, 7, 12, false},
		{"untagged", []string{}, []string{}, 7, 12, true},
		{"untagged privileged assignment", []string{}, []string{}, 12, 12, false},
		{"missing ordinary route", nil, []string{}, 7, 12, false},
		{"missing job tags", []string{}, nil, 7, 12, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines/7/bridges", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[{"name":"release","downstream_pipeline":{"id":8,"project_id":42,"sha":"abc","status":"success"}}]`)
			})
			mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("include_retried") != "true" {
					t.Error("missing parent attempt history")
				}
				var plan checkJob
				plan.Name, plan.Status, plan.ID = "Check: release plan", "success", 20
				plan.Pipeline.ID, plan.Pipeline.SHA, plan.Commit.ID = 7, "abc", "abc"
				plan.Runner.ID, plan.Tags = tc.runner, tc.tags
				if err := json.NewEncoder(w).Encode([]checkJob{plan}); err != nil {
					t.Error(err)
				}
			})
			mux.HandleFunc("GET /projects/42/releases", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[{"tag_name":"v1"}]`)
			})
			mux.HandleFunc("GET /projects/42/pipelines", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("source") == "parent_pipeline" {
					_, _ = fmt.Fprint(w, `[{"id":8,"source":"parent_pipeline","ref":"release-request/v1","sha":"abc","status":"success"}]`)

					return
				}
				_, _ = fmt.Fprint(w, `[
					{"id":7,"source":"push","ref":"release-request/v1","sha":"abc","status":"success"},
					{"id":9,"source":"push","ref":"main","sha":"final","status":"skipped"},
					{"id":10,"source":"push","ref":"v1","sha":"final","status":"skipped"}]`)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			d.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: tc.ordinary},
			}
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc", Conclusion: conclusionSuccess}
			err := d.VerifyBuildahDelivery(t.Context(), run, "final", "v1", tc.before)
			if tc.wantOK && err != nil || !tc.wantOK && !errors.Is(err, ErrVerification) {
				t.Fatalf("want accepted=%t, got %v", tc.wantOK, err)
			}
		})
	}
}

func TestLinkedReleaseHistory(t *testing.T) {
	history := deliveryHistory{
		review: RunResult{ID: "1", HeadSHA: "head"}, snapshot: RunResult{ID: "2", HeadSHA: "merge"}, snapshotID: 3,
	}
	run := RunResult{ID: "4", HeadSHA: "merge"}
	rows := []gitlabPipeline{
		{ID: 7, Source: "push", Status: jobSkipped, SHA: "final", Ref: "v1"},
		{ID: 6, Source: "push", Status: jobSkipped, SHA: "final", Ref: defaultBranch},
		{ID: 4, Source: "push", Status: conclusionSuccess, SHA: "merge", Ref: "release-request/v1"},
		{ID: 2, Source: "push", Status: conclusionSuccess, SHA: "merge", Ref: defaultBranch},
		{ID: 1, Source: "merge_request_event", Status: conclusionSuccess, SHA: "head"},
	}
	check := func(parents []gitlabPipeline) error {
		return history.checkParents(parents, map[int64]bool{3: true, 5: true}, run, "final", "v1")
	}
	if err := check(rows); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func([]gitlabPipeline){
		"repeated skip":     func(p []gitlabPipeline) { p[0].Ref = defaultBranch },
		"child reused":      func(p []gitlabPipeline) { p[0].ID = 3 },
		"wrong source":      func(p []gitlabPipeline) { p[3].SHA = "head" },
		"wrong request":     func(p []gitlabPipeline) { p[2].Ref = "release-request/v2" },
		"unproven recovery": func(p []gitlabPipeline) { p[2].Status = gitlabCanceled },
	} {
		got := slices.Clone(rows)
		change(got)
		if check(got) == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if check(rows[1:]) == nil || check(slices.Concat(rows, rows[:1])) == nil {
		t.Fatal("accepted missing or additional pipeline")
	}
}

func TestConsecutiveHistory(t *testing.T) {
	first := RunResult{ID: "1", HeadSHA: "a", Release: Release{TagName: "v1", Commit: "b"}}
	next := RunResult{ID: "5", HeadSHA: "c", Release: Release{TagName: "v2", Commit: "d"}}
	children := []gitlabPipeline{
		{ID: 2, Source: "parent_pipeline", Status: conclusionSuccess, SHA: "a", Ref: "release-request/v1"},
		{ID: 6, Source: "parent_pipeline", Status: conclusionSuccess, SHA: "c", Ref: "release-request/v2"},
	}
	parents := []gitlabPipeline{
		{ID: 1, Source: "push", Status: conclusionSuccess, SHA: "a", Ref: "release-request/v1"},
		{ID: 3, Source: "push", Status: jobSkipped, SHA: "b", Ref: defaultBranch},
		{ID: 4, Source: "push", Status: jobSkipped, SHA: "b", Ref: "v1"},
		{ID: 5, Source: "push", Status: conclusionSuccess, SHA: "c", Ref: "release-request/v2"},
		{ID: 7, Source: "push", Status: jobSkipped, SHA: "d", Ref: defaultBranch},
		{ID: 8, Source: "push", Status: jobSkipped, SHA: "d", Ref: "v2"},
	}
	if err := checkConsecutiveHistory(first, next, 2, 6, children, parents); err != nil {
		t.Fatal(err)
	}
	if checkConsecutiveHistory(first, next, 6, 2, children, parents) == nil {
		t.Fatal("accepted child from the wrong request")
	}
	for name, change := range map[string]func([]gitlabPipeline){
		"repeated job pipeline": func(p []gitlabPipeline) { p[4].ID = p[1].ID },
		"previous main":         func(p []gitlabPipeline) { p[4].SHA = "b" },
		"crossed tags":          func(p []gitlabPipeline) { p[2].Ref, p[5].Ref = p[5].Ref, p[2].Ref },
		"extra execution":       func(p []gitlabPipeline) { p[4].Status = conclusionSuccess },
	} {
		got := slices.Clone(parents)
		change(got)
		if checkConsecutiveHistory(first, next, 2, 6, children, got) == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
