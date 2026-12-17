// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabGoReleaseArchives_BindsSignerToBuildPipeline(t *testing.T) {
	mux := http.NewServeMux()
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	tags := []string{"lab"}
	d.endpoint.Runners = labcontract.Runners{{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: tags}}
	run := RunResult{Repo: Repo{ID: 3}, ID: "7", HeadSHA: "request"}
	mux.HandleFunc("GET /projects/3/pipelines/7/bridges", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"name":"release","downstream_pipeline":{"id":8,"project_id":3,"sha":"request","status":"success"}}]`)
	})
	routes := releaseRoutes(tags, tags, "go")
	jobs := make([]checkJob, 0, len(routes))
	for name := range routes {
		job := checkJob{handoffJob: handoffJob{ID: int64(len(jobs) + 10), Name: name, Status: conclusionSuccess, Tags: tags}}
		job.Runner.ID = 42
		job.Pipeline.ID, job.Pipeline.SHA, job.Commit.ID = 8, run.HeadSHA, run.HeadSHA
		jobs = append(jobs, job)
		mux.HandleFunc(fmt.Sprintf("GET /projects/3/jobs/%d/artifacts", job.ID), func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, name)
		})
	}
	mux.HandleFunc("GET /projects/3/pipelines/8/jobs", func(w http.ResponseWriter, _ *http.Request) {
		if err := json.NewEncoder(w).Encode(jobs); err != nil {
			t.Error(err)
		}
	})
	build, sign, err := d.GoReleaseArchives(t.Context(), run)
	if err != nil || string(build) != releaseFilesJob || string(sign) != releaseSignJob {
		t.Fatalf("build %q, signer %q: %v", build, sign, err)
	}
	for i := range jobs {
		if jobs[i].Name == releaseSignJob {
			jobs[i].Pipeline.ID++
		}
	}
	if _, _, err := d.GoReleaseArchives(t.Context(), run); !errors.Is(err, ErrVerification) {
		t.Fatalf("expected rejection of signer from another child at the same SHA, got %v", err)
	}
}
