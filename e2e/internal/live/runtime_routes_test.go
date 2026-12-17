// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabRuntimeRoutes(t *testing.T) {
	const build = "Runtime build amd64: [amd64, go]"
	const sign = "Runtime sign: [go]"
	for _, tc := range []struct {
		name   string
		before int64
		change func(*checkJob)
	}{
		{"matching", 12, nil},
		{"replaced_registration", 11, nil},
		{"second_build_wrong_id", 12, func(j *checkJob) {
			if j.Name == build {
				j.Runner.ID = 13
			}
		}},
		{"second_build_wrong_tags", 12, func(j *checkJob) {
			if j.Name == build {
				j.Tags = []string{}
			}
		}},
		{"signer_on_builder", 12, func(j *checkJob) {
			if j.Name == sign {
				j.Runner.ID = 12
			}
		}},
		{"signer_wrong_tags", 12, func(j *checkJob) {
			if j.Name == sign {
				j.Tags = []string{"builder"}
			}
		}},
		{"wrong_matrix_leg", 12, func(j *checkJob) {
			if j.Name == build {
				j.Name = "Runtime build amd64: [amd64, full]"
			}
		}},
		{"wrong_revision", 12, func(j *checkJob) {
			if j.Name == "Runtime plan" {
				j.Commit.ID = "other"
			}
		}},
		{"optional_promotion", 12, func(j *checkJob) {
			if j.Name == "Runtime promote: [base]" {
				j.Optional = true
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := runtimePipelineFixture()
			if tc.change != nil {
				for i := range jobs {
					tc.change(&jobs[i])
				}
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
				if err := json.NewEncoder(w).Encode(jobs); err != nil {
					t.Error(err)
				}
			})
			d := runtimeDriver(t, mux)
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
			_, err := d.runtimeJobs(t.Context(), run, tc.before, []string{"base", "go"})
			if tc.name == "matching" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrVerification) {
				t.Fatalf("expected verification failure, got %v", err)
			}
		})
	}
}

func runtimeDriver(t *testing.T, mux *http.ServeMux) *GitLabDriver {
	t.Helper()
	mux.HandleFunc("GET /projects/42/pipelines/{id}/bridges", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("GET /projects/42/runners", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tag_list") != "builder" {
			t.Error("expected privileged runner lookup")
		}
		_, _ = fmt.Fprint(w, `[{"id":12,"description":"lab-gitlab-runner-privileged","status":"online","paused":false}]`)
	})
	d := &GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	d.endpoint.Runners = labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, Tags: []string{}},
		{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfilePrivileged, Exclusive: true, Tags: []string{"builder"}},
	}

	return d
}

func TestGitLabRuntimeRetry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]checkJob)
	}{
		{"matching", nil},
		{"replacement build", func(j []checkJob) { j[1].ID = 33 }},
		{"lost original promotion", func(j []checkJob) { j[8].ID = 34 }},
		{"different retry", func(j []checkJob) { j[0].ID = 35 }},
		{"privileged retry", func(j []checkJob) { j[0].Runner.ID = 12 }},
		{"optional retry", func(j []checkJob) { j[0].Optional = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var retried atomic.Bool
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("include_retried") != "true" {
					t.Error("missing job history")
				}
				jobs := runtimePipelineFixture()
				if retried.Load() {
					retry := jobs[7]
					retry.ID = 11
					jobs = append([]checkJob{retry}, jobs...)
					if tc.change != nil {
						tc.change(jobs)
					}
				}
				if err := json.NewEncoder(w).Encode(jobs); err != nil {
					t.Error(err)
				}
			})
			mux.HandleFunc("POST /projects/42/jobs/8/retry", func(w http.ResponseWriter, _ *http.Request) {
				if retried.Swap(true) {
					t.Error("duplicate retry")
				}
				_, _ = fmt.Fprint(w, `{"id":11,"name":"Runtime promote: [base]"}`)
			})
			mux.HandleFunc("GET /projects/42/jobs/11", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"id":11,"name":"Runtime promote: [base]","status":"success"}`)
			})
			mux.HandleFunc("GET /projects/42/pipelines/7", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"id":7,"sha":"abc","source":"push","ref":"main","status":"success"}`)
			})
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
			id, err := runtimeDriver(t, mux).RetryRuntimePromotion(t.Context(), t, run, 12, []string{"base", "go"})
			if !retried.Load() || (tc.change == nil && (id != 11 || err != nil)) || (tc.change != nil && !errors.Is(err, ErrVerification)) {
				t.Fatalf("unexpected retry %d: %v", id, err)
			}
		})
	}
}

func runtimePipelineFixture() []checkJob {
	jobs := make([]checkJob, 0, 10)
	for i, name := range []string{
		"Runtime build amd64: [amd64, base]", "Runtime build amd64: [amd64, go]",
		"Runtime plan", "Runtime publish: [base]", "Runtime publish: [go]",
		"Runtime sign: [base]", "Runtime sign: [go]", "Runtime promote: [base]", "Runtime promote: [go]",
		"Runtime verify plan",
	} {
		var job checkJob
		job.Name, job.Status, job.ID = name, conclusionSuccess, int64(i+1)
		job.Pipeline.ID, job.Pipeline.SHA, job.Commit.ID = 7, "abc", "abc"
		job.Runner.ID, job.Tags = 8, []string{}
		if i < 2 {
			job.Runner.ID, job.Tags = 12, []string{"builder"}
		}
		jobs = append(jobs, job)
	}

	return jobs
}

func TestGitLabRuntimePromotionJobs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*[]checkJob, *[]checkJob)
		bridge string
	}{
		{name: "matching"},
		{name: "retried build", change: func(request, _ *[]checkJob) {
			retry := (*request)[0]
			retry.ID = 20
			*request = append(*request, retry)
		}},
		{name: "replaced build", change: func(request, _ *[]checkJob) { (*request)[0].ID = 20 }},
		{name: "skipped leg", change: func(request, _ *[]checkJob) { (*request)[1].Status = jobSkipped }},
		{name: "changed runner", change: func(request, _ *[]checkJob) { (*request)[0].Runner.ID++ }},
		{name: "final rebuild", change: func(_, final *[]checkJob) {
			build := runtimePipelineFixture()[0]
			build.Pipeline.ID, build.ID = 8, 20
			*final = append(*final, build)
		}},
		{name: "request bridge", bridge: "7"},
		{name: "final bridge", bridge: "8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			request := runtimePipelineFixture()
			final := []checkJob{request[7]}
			final[0].Name, final[0].Pipeline.ID, final[0].ID = "Runtime promote release", 8, 11
			if tc.bridge != "" {
				mux.HandleFunc("GET /projects/42/pipelines/"+tc.bridge+"/bridges", func(w http.ResponseWriter, _ *http.Request) {
					_, _ = fmt.Fprint(w, `[{"id":21}]`)
				})
			}
			mux.HandleFunc("GET /projects/42/pipelines/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("include_retried") != "true" {
					t.Error("missing job history")
				}
				jobs := request
				if r.PathValue("id") == "8" {
					jobs = final
				}
				if err := json.NewEncoder(w).Encode(jobs); err != nil {
					t.Error(err)
				}
			})
			d := runtimeDriver(t, mux)
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
			before, err := d.indexedPipelineJobs(t.Context(), d.projectURL(run.Repo), run.ID, run.HeadSHA)
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(&request, &final)
			}
			err = d.checkRuntimePromotionJobs(t.Context(), run, "8", before, 12)
			if (tc.name == "matching" && err != nil) || (tc.name != "matching" && !errors.Is(err, ErrVerification)) {
				t.Fatalf("unexpected promotion inventory result: %v", err)
			}
		})
	}
}

func TestGitLabRuntimeReleaseHistory(t *testing.T) {
	const request = "release-request/v1.2.3"
	const final = "v1.2.3"
	for _, tc := range []struct {
		name   string
		change func([]runtimeTag, []gitlabPipeline)
	}{
		{"matching", nil},
		{"unprotected request", func(tags []runtimeTag, _ []gitlabPipeline) { tags[0].Protected = false }},
		{"lightweight final", func(tags []runtimeTag, _ []gitlabPipeline) { tags[1].Message = "" }},
		{"retargeted", func(tags []runtimeTag, _ []gitlabPipeline) { tags[0].Commit.ID = "other" }},
		{"duplicated tag", func(tags []runtimeTag, _ []gitlabPipeline) { tags[1] = tags[0] }},
		{"unexpected branch", func(_ []runtimeTag, p []gitlabPipeline) { p[0].Ref = "main" }},
		{"replaced request", func(_ []runtimeTag, p []gitlabPipeline) { p[0].ID++ }},
		{"wrong source", func(_ []runtimeTag, p []gitlabPipeline) { p[1].Source = "api" }},
		{"duplicate pipeline", func(_ []runtimeTag, p []gitlabPipeline) { p[1] = p[0] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tags := []runtimeTag{{Name: request}, {Name: final}}
			pipelines := make([]gitlabPipeline, len(tags))
			for i := range tags {
				tags[i].Commit.ID, tags[i].Message, tags[i].Protected = "abc", "annotated", true
				pipelines[i] = gitlabPipeline{ID: int64(i + 1), Ref: tags[i].Name, Source: string(TriggerPush), SHA: "abc", Status: conclusionSuccess}
			}
			if tc.change != nil {
				tc.change(tags, pipelines)
			}
			want := map[string]string{request: "1", final: "2"}
			err := checkRuntimeTags(tags, want, "abc")
			if err == nil {
				err = checkRuntimePipelines(pipelines, want, "abc")
			}
			if (tc.change == nil) != (err == nil) {
				t.Fatalf("unexpected runtime history result: %v", err)
			}
		})
	}
}

func TestForgejoRuntimeBuilder(t *testing.T) {
	ordinary := labcontract.RunnerPool{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, Tags: []string{"ordinary"}}
	nested := labcontract.RunnerPool{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfileNestedContainer, Exclusive: true, Tags: []string{"nested"}}
	compose := labcontract.RunnerPool{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobBackend: labcontract.JobBackendPodman, Exclusive: true, Tags: []string{"compose"}}
	shared, arm := nested, nested
	shared.Exclusive = false
	arm.Platform = labcontract.LinuxARM64
	for _, tc := range []struct {
		pools labcontract.Runners
		want  string
	}{
		{labcontract.Runners{ordinary, compose, nested}, "nested"},
		{labcontract.Runners{ordinary, compose}, "compose"},
		{labcontract.Runners{ordinary, shared}, ""},
		{labcontract.Runners{ordinary, arm}, ""},
		{labcontract.Runners{ordinary}, ""},
	} {
		got, err := ForgejoRuntimeBuilder(labcontract.Endpoint{Runners: tc.pools})
		if tc.want == "" {
			if !errors.Is(err, ErrMissingInput) {
				t.Errorf("accepted unavailable builder: %+v", got)
			}
		} else if err != nil || len(got.Tags) != 1 || got.Tags[0] != tc.want {
			t.Errorf("want %s, got %+v: %v", tc.want, got, err)
		}
	}
}
