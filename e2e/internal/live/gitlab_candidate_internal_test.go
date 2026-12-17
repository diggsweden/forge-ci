// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabCandidate_RetryHistory(t *testing.T) {
	t.Parallel()
	ordinary, build := []string{"ordinary"}, []string{"kaniko"}
	job := func(id int64, name, status string, runner int64, tags []string) handoffJob {
		t.Helper()
		row := handoffJob{ID: id, Name: name, Status: status, Tags: tags}
		row.Runner.ID = runner

		return row
	}
	gate := job(1, CandidateCheckpoint, gitlabCanceled, 1, ordinary)
	retry := job(2, CandidateCheckpoint, conclusionSuccess, 1, ordinary)
	blocked := job(3, releaseSignJob, gitlabCanceled, 0, ordinary)
	// Keep the observed job inventory independent of the route expectations.
	history := make([]handoffJob, 0, 25)
	history = append(history,
		retry, blocked, gate,
		job(4, "Promote: images", gitlabCanceled, 0, ordinary),
		job(5, "Publish: release", gitlabCanceled, 0, ordinary),
		job(6, "Publish: tidy up", gitlabCanceled, 0, ordinary),
		job(7, "Summary: release", gitlabCanceled, 0, ordinary),
		job(8, "Summary: release failed", jobSkipped, 0, ordinary),
	)
	for _, name := range []string{
		"Check: signing access", "Check: publishing access", "Check: release request", "Check: registry access",
		"Prepare: changelog", "Prepare: release commit and tag", "Images: plan", "Images: publish",
		"Sign: files and images", "Promote: images", "Publish: release", "Publish: tidy up", "Summary: release",
	} {
		history = append(history, job(int64(len(history)+1), name, conclusionSuccess, 1, ordinary))
	}
	for _, name := range []string{"Check: consumer checks", "Build: go", "Build: release files", "Images: build (amd64)"} {
		history = append(history, job(int64(len(history)+1), name, conclusionSuccess, 2, build))
	}
	if checkReleaseJobs(history, ordinary, build, releaseContainer) == nil {
		t.Fatal("ordinary release admitted checkpoint jobs")
	}
	current, attempt, err := candidateAttempts(history, gate.ID, ordinary)
	if err != nil || attempt != retry.ID {
		t.Fatalf("retry %d: %v", attempt, err)
	}
	if err = checkReleaseJobs(current, ordinary, build, releaseContainer); err != nil {
		t.Fatal(err)
	}
	index, err := pipelineJobIndex(current)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := candidatePreparation(index)
	if err != nil {
		t.Fatal(err)
	}
	stop := CandidateRelease{prepared: prepared}
	if err := stop.checkPreparation(current); err != nil {
		t.Fatal(err)
	}
	for i, row := range current {
		if prepared[row.Name] == 0 {
			continue
		}
		replaced := slices.Clone(current)
		replaced[i].ID = 999
		if stop.checkPreparation(replaced) == nil {
			t.Errorf("accepted rerun of %s", row.Name)
		}
		delete(index, row.Name)
		if _, err := candidatePreparation(index); err == nil {
			t.Errorf("accepted missing %s", row.Name)
		}
		index[row.Name] = row
	}
	optionalGate, optionalRetry := gate, retry
	optionalGate.Optional, optionalRetry.Optional = true, true
	replace := func(i int, row handoffJob) []handoffJob {
		t.Helper()
		rows := slices.Clone(history)
		rows[i] = row

		return rows
	}
	for _, tc := range []struct {
		name string
		jobs []handoffJob
	}{
		{"missing_checkpoint", slices.Delete(slices.Clone(history), 2, 3)},
		{"missing_retry", history[1:]},
		{"second_retry", append(slices.Clone(history), job(101, CandidateCheckpoint, conclusionSuccess, 1, ordinary))},
		{"reused_id", replace(0, job(1, CandidateCheckpoint, conclusionSuccess, 1, ordinary))},
		{"signer_ran", replace(1, job(3, releaseSignJob, gitlabCanceled, 1, ordinary))},
		{"publisher_canceled", replace(1, job(3, imagePublisher, gitlabCanceled, 0, ordinary))},
		{"optional_gate", replace(2, optionalGate)},
		{"optional_retry", replace(0, optionalRetry)},
		{"gate_wrong_tags", replace(2, job(1, CandidateCheckpoint, gitlabCanceled, 1, build))},
		{"retry_wrong_tags", replace(0, job(2, CandidateCheckpoint, conclusionSuccess, 1, build))},
		{"gate_on_builder", replace(2, job(1, CandidateCheckpoint, gitlabCanceled, 2, ordinary))},
		{"retry_on_builder", replace(0, job(2, CandidateCheckpoint, conclusionSuccess, 2, ordinary))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := candidateAttempts(tc.jobs, gate.ID, ordinary); err == nil {
				t.Fatal("accepted invalid child history")
			}
		})
	}
}

func TestGitLabCandidate_RetryOriginalChild(t *testing.T) {
	t.Parallel()
	const project = "/projects/42"
	const child = project + "/pipelines/8"
	for _, tc := range []struct {
		name, ref, marker string
		wantErr           bool
	}{
		{"same_child", "release-request/v0.1.0", "CANDIDATE_RETRIED:abc:10:11:END", false},
		{"different_request", "main", "CANDIDATE_RETRIED:abc:10:11:END", true},
		{"different_checkpoint", "release-request/v0.1.0", "CANDIDATE_RETRIED:abc:12:11:END", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			var retries atomic.Int32
			mux.HandleFunc("POST "+project+"/variables", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
			})
			mux.HandleFunc("POST "+child+"/retry", func(w http.ResponseWriter, _ *http.Request) {
				retries.Add(1)
				w.WriteHeader(http.StatusOK)
			})
			mux.HandleFunc("GET "+child, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"id":8,"source":"parent_pipeline","sha":"abc","ref":%q,"status":"success"}`, tc.ref)
			})
			mux.HandleFunc("GET "+child+"/jobs", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("include_retried") != "true" {
					t.Error("attempt history not requested")
				}
				const pipeline = `"pipeline":{"id":8,"sha":"abc"},"commit":{"id":"abc"}`
				const binding = pipeline + `,"runner":{"id":1},"tag_list":["ordinary"]`
				_, _ = fmt.Fprintf(w, `[ {%s,"id":8,"name":"Images: build (amd64)","status":"success","runner":{"id":2},"tag_list":["kaniko"]},
					{%s,"id":9,"name":"Images: publish","status":"success"},
					{%s,"id":10,"name":%q,"status":"canceled"},
					{%s,"id":11,"name":%q,"status":"success"} ]`, pipeline, binding, binding, CandidateCheckpoint, binding, CandidateCheckpoint)
			})
			mux.HandleFunc("GET "+project+"/jobs/11/trace", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintln(w, tc.marker)
			})
			driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			driver.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{"ordinary"}},
			}
			stop := CandidateRelease{InterruptedRelease: InterruptedRelease{
				Parent: RunResult{ID: "7", HeadSHA: "abc", Status: gitlabCanceled, Repo: Repo{ID: 42}},
				Child:  8, Job: 10, project: driver.endpoint.APIBaseURL + project, request: "release-request/v0.1.0",
			}, prepared: map[string]int64{imageBuilder: 8, imagePublisher: 9}}
			err := driver.RetryCandidate(t.Context(), stop)
			if retries.Load() != 1 || (err != nil) != tc.wantErr {
				t.Fatalf("child retries=%d: %v", retries.Load(), err)
			}
		})
	}
}

func TestGitLabCandidate_BlockedUntilRetry(t *testing.T) {
	t.Parallel()
	index := map[string]handoffJob{CandidateCheckpoint: {ID: 1, Name: CandidateCheckpoint, Status: gitlabRunning}}
	for i, name := range []string{releaseSignJob, promotionJob, releasePublishJob, tidyJob} {
		index[name] = handoffJob{Name: name, ID: int64(i + 2), Status: "created"}
	}
	if _, err := candidateGateJob(index); err != nil {
		t.Fatal(err)
	}
	signer := index[releaseSignJob]
	signer.Status = gitlabRunning
	index[releaseSignJob] = signer
	if _, err := candidateGateJob(index); err == nil {
		t.Fatal("accepted a signer already running at the checkpoint")
	}
	gate := index[CandidateCheckpoint]
	gate.Status = gitlabCanceled
	index[CandidateCheckpoint] = gate
	for _, name := range []string{promotionJob, releasePublishJob, tidyJob} {
		row := index[name]
		row.Status = gitlabCanceled
		index[name] = row
	}
	if checkCanceledCandidate(index, 1) == nil {
		t.Fatal("accepted a running signer after cancellation")
	}
	signer.Status = jobSkipped
	index[releaseSignJob] = signer
	if err := checkCanceledCandidate(index, 1); err != nil {
		t.Fatal(err)
	}
}
