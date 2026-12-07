// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-github/v91/github"
)

func TestGitHubLendingReceipt_RejectsMissingAndInvalidInputs(t *testing.T) {
	t.Parallel()

	for _, key := range []string{GitHubLendingRunEnv, GitHubLendingCommitEnv, GitHubLendingWorkerEnv} {
		for _, bad := range []string{"", "-1", "main"} {
			inputs := map[string]string{GitHubLendingRunEnv: "90", GitHubLendingCommitEnv: strings.Repeat("a", 40), GitHubLendingWorkerEnv: "18"}

			inputs[key] = bad
			if _, err := ReadGitHubLendingReceipt(func(key string) string { return inputs[key] }); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: expected field-specific error, got %v", key, bad, err)
			}
		}
	}
}

func TestGitHubLendingReceipt_BindsRunAttemptAndWorker(t *testing.T) {
	t.Parallel()

	receipt := GitHubLendingReceipt{runID: 90, workerID: 18, commit: strings.Repeat("a", 40)}

	var run github.WorkflowRun
	if err := json.Unmarshal([]byte(`{"id":90,"run_attempt":1,"event":"workflow_dispatch","path":".github/workflows/lend-runner.yml","head_sha":"`+receipt.commit+`","status":"completed","conclusion":"success"}`), &run); err != nil {
		t.Fatal(err)
	}

	if !receipt.matchesRun(&run) {
		t.Fatal("the approved first attempt did not match")
	}

	*run.RunAttempt = 2
	if receipt.matchesRun(&run) {
		t.Fatal("a rerun must not count as the original dispatch")
	}

	var job github.WorkflowJob
	if err := json.Unmarshal([]byte(`{"id":94,"run_id":90,"run_attempt":1,"runner_id":18,"name":"Lend one linux/amd64 runner","status":"completed","conclusion":"success","steps":[
		{"name":"Check the request","status":"completed","conclusion":"success"},
		{"name":"Check Forgejo reachability without a registration token","status":"completed","conclusion":"success"},
		{"name":"Fetch the lending script","status":"completed","conclusion":"success"},
		{"name":"Lend this VM for one job","status":"completed","conclusion":"success"}]}`), &job); err != nil {
		t.Fatal(err)
	}

	if !receipt.matchesJob(&job) {
		t.Fatal("the approved worker and completed steps did not match")
	}

	*job.Name = "Lend one linux/amd64"
	if receipt.matchesJob(&job) {
		t.Fatal("a job missing the published name's suffix must not count")
	}

	*job.Name = "Lend one linux/amd64 runner"

	*job.RunnerID = 19
	if receipt.matchesJob(&job) {
		t.Fatal("a different worker must not count")
	}

	*job.RunnerID = 18

	*job.Steps[1].Conclusion = "skipped"
	if receipt.matchesJob(&job) {
		t.Fatal("a skipped reachability check must not count")
	}
}

func TestGitHubLendingReceipt_RestrictsRepositorySelection(t *testing.T) {
	t.Parallel()

	inputs := map[string]string{GitHubLendingRunEnv: "90", GitHubLendingCommitEnv: strings.Repeat("a", 40), GitHubLendingWorkerEnv: "18"}
	read := func(key string) string { return inputs[key] }

	for _, tc := range []struct{ input, want string }{
		{"", githubLendingRepo},
		{"runner-lender-private-test1", "runner-lender-private-test1"},
		{"other/runner-lender-private-test1", ""},
		{"unrelated", ""},
	} {
		inputs[GitHubLendingRepoEnv] = tc.input

		receipt, err := ReadGitHubLendingReceipt(read)
		if receipt.repo != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("repo %q: got %q, err=%v; want %q", tc.input, receipt.repo, err, tc.want)
		}
	}
}
