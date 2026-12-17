// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestExternalConsumer_ReportingInputs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inputs  map[string]any
		want    consumerReport
		wantErr error
	}{
		{"default", nil, consumerReport{nanoComponent, "PR check results"}, nil},
		{"disabled", map[string]any{"pr-comment": false}, consumerReport{nanoComponent, ""}, nil},
		{"named", map[string]any{"job-name": "Quality checks", "pr-comment-job-name": "Review"}, consumerReport{"Quality checks", "Review"}, nil},
		{"dynamic", map[string]any{"pr-comment": "$ENABLE"}, consumerReport{}, ErrVerification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := consumerReporting(tc.inputs)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("report=%+v err=%v", got, err)
			}
		})
	}
}

func TestExternalConsumer_ReporterPolicy(t *testing.T) {
	report := consumerReport{"Quality checks", "Review"}
	entry := func(job string) map[string]any {
		return map[string]any{"component": "lab.invalid/team/engine/check@pin", "inputs": map[string]any{"job-name": job}}
	}
	workflow := func(rule map[string]any) map[string]any {
		return map[string]any{"workflow": map[string]any{"rules": []any{rule}}}
	}
	for _, tc := range []struct {
		name      string
		body, job map[string]any
		valid     bool
	}{
		{"plain", workflow(map[string]any{"if": `$CI_PIPELINE_SOURCE == "merge_request_event"`}), entry("unit"), true},
		{"overlay", map[string]any{"Review": map[string]any{"script": "exit 0"}}, entry("unit"), false},
		{"default", map[string]any{"default": map[string]any{}}, entry("unit"), false},
		{"workflow_variables", workflow(map[string]any{"variables": map[string]any{}}), entry("unit"), false},
		{"name_collision", nil, entry("Review"), false},
		{"dynamic_name", nil, entry("$NAME"), false},
		{"nested_include", nil, map[string]any{"local": "job.yml"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateConsumerGate(tc.body, []any{tc.job}, report)
			if (err == nil) != tc.valid {
				t.Fatalf("policy verdict: %v", err)
			}
		})
	}
}

func TestExternalConsumer_ResultsOnMR(t *testing.T) {
	const note = `{"id":11,"author":{"id":12},"body":"<!-- forge-ci:pr-check-results -->\nchecks"}`
	required := mrJob(8, "unit", "success") + "," + mrJob(9, "Quality checks", "success") + ","
	report := strings.Replace(mrJob(10, "Review", "success"), `"id":10`, `"id":10,"allow_failure":true`, 1)
	for _, tc := range []struct {
		name, job, notes string
		valid            bool
	}{
		{"custom_names", report, note, true},
		{"optional_failure", strings.Replace(report, "success", "failed", 1), note, false},
		{"stale_head", strings.ReplaceAll(report, "abc", "def"), note, false},
		{"wrong_job", strings.Replace(report, "Review", "another", 1), note, false},
		{"missing", report, "", false},
		{"duplicate", report, note + "," + note, false},
		{"wrong_author", report, strings.Replace(note, "12", "13", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := mrJobAPI(t, required+tc.job, nil)
			mux.HandleFunc("GET /projects/42/merge_requests/3/notes", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "["+tc.notes+"]") })
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			d.endpoint.Runners = labcontract.Runners{{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{"lab"}}}
			run := RunResult{Repo: Repo{ID: 42}, ID: "7", HeadSHA: "abc", Conclusion: conclusionSuccess}
			c := ExternalConsumer{Head: "abc", report: consumerReport{"Quality checks", "Review"}}
			id, err := d.ConsumerResults(t.Context(), c, run, 3, 12)
			if tc.valid && (err != nil || id != 11) || !tc.valid && !errors.Is(err, ErrVerification) {
				t.Fatalf("id=%d err=%v", id, err)
			}
		})
	}
}
