// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/google/go-github/v91/github"
)

type testAPI struct{ client *http.Client }

func TestGitLabMergeSnapshotFailure(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("GET /projects/42/pipelines/7/bridges", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"name":"Build: snapshot","downstream_pipeline":{"id":8,"project_id":42,"sha":"abc","status":"failed"}}]`)
	})
	mux.HandleFunc("GET /projects/42/pipelines/8/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"name":"Snapshot: publish private-app","id":9,"status":"failed"}]`)
	})
	mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "trivy: command not found; private trace")
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	run := RunResult{ID: "7", HeadSHA: "abc"}
	d.addFailureDetails(t.Context(), Repo{ID: 42}, Trigger{Kind: TriggerPush, Workflow: "snapshot.yml"}, &run)
	got := run.FailureMarkers()
	if !strings.Contains(got, "job 9") || !strings.Contains(got, "trivy") || strings.Contains(got, "private") || run.Details != "" {
		t.Fatalf("expected sanitized child failure, got %q", got)
	}
}

func TestForgejoOwnerInventory(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /packages/", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1":
			_, _ = fmt.Fprint(w, `[{"id":7,"name":"private","repository":{"id":12}},{"id":9}]`)
		case "2":
			_, _ = fmt.Fprint(w, `[{"id":5}]`)
		default:
			_, _ = fmt.Fprint(w, `[]`)
		}
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	before, err := d.OwnerInventory(t.Context())
	if err != nil || len(before) != 3 {
		t.Fatalf("read inventory: %v", err)
	}
	if err = d.VerifyOwnerInventory(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	original := before[7]
	original.Repository.ID = 11
	before[7] = original
	delete(before, 9)
	delete(before, 5)
	before[6] = packageIdentity{ID: 6}
	err = d.VerifyOwnerInventory(t.Context(), before)
	if !errors.Is(err, ErrVerification) || !strings.Contains(err.Error(), "added=[5 9] removed=[6] changed=[7]") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected only numeric inventory differences, got %v", err)
	}
}

func TestForgejoDevelopmentSeed(t *testing.T) {
	for _, tc := range []struct {
		name, first string
		retry       bool
	}{
		{"not indexed", `[]`, true},
		{"invalid list", `null`, false},
		{"wrong head", `[{"name":"main","commit":{"id":"other"}}]`, false},
		{"unexpected branch", `[{"name":"extra","commit":{"id":"seed"}}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/lab/app/branches", func(w http.ResponseWriter, _ *http.Request) {
				if reads.Add(1) == 1 {
					_, _ = fmt.Fprint(w, tc.first)

					return
				}
				_, _ = fmt.Fprint(w, `[{"name":"main","commit":{"id":"seed"}}]`)
			})
			mux.HandleFunc("GET /repos/lab/app/{inventory}", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[]`)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			err := d.VerifyDevelopmentRefs(t.Context(), Repo{Owner: "lab", Name: "app"}, map[string]string{"main": "seed"})
			if tc.retry && (err != nil || reads.Load() != 2) ||
				!tc.retry && (!errors.Is(err, ErrVerification) || reads.Load() != 1) {
				t.Fatalf("reads=%d error=%v", reads.Load(), err)
			}
		})
	}
}

func TestForgejoOpenPR(t *testing.T) {
	const branches = `[{"name":"main","commit":{"id":"a"}},{"name":"feature","commit":{"id":"b"}}]`
	const opened = `{"number":7,"state":"open","merged":false,"head":{"ref":"feature","sha":"b"},"base":{"ref":"main","sha":"a"}}`
	for _, tc := range []struct {
		name, refs, response string
		writes               int32
		ok                   bool
	}{
		{"indexed later", branches, opened, 1, true},
		{"moved before create", strings.Replace(branches, `"b"`, `"c"`, 1), opened, 0, false},
		{"moved during create", branches, strings.Replace(opened, `"a"`, `"c"`, 1), 1, false},
		{"missing number", branches, strings.Replace(opened, `"number":7,`, "", 1), 1, false},
		{"closed", branches, strings.Replace(opened, `"open"`, `"closed"`, 1), 1, false},
		{"merged", branches, strings.Replace(opened, "false", "true", 1), 1, false},
		{"missing merged", branches, strings.Replace(opened, `"merged":false,`, "", 1), 1, false},
		{"uncertain write", branches, "", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, writes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/lab/app/branches", func(w http.ResponseWriter, _ *http.Request) {
				if reads.Add(1) == 1 && tc.ok {
					_, _ = fmt.Fprint(w, `[{"name":"main","commit":{"id":"a"}}]`)

					return
				}
				_, _ = fmt.Fprint(w, tc.refs)
			})
			mux.HandleFunc("POST /repos/lab/app/pulls", func(w http.ResponseWriter, _ *http.Request) {
				writes.Add(1)
				if tc.response == "" {
					w.WriteHeader(http.StatusBadGateway)
				}
				_, _ = fmt.Fprint(w, tc.response)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			repo := Repo{Owner: "lab", Name: "app", openedPR: new(pull)}
			err := d.openPR(t.Context(), repo, pushedPR{head: "feature", base: "main", headSHA: "b", baseSHA: "a"})
			if tc.ok && repo.openedPR.Number != 7 {
				t.Fatal("lost the created pull request number")
			}
			if (err == nil) != tc.ok || writes.Load() != tc.writes || tc.ok && reads.Load() != 2 {
				t.Fatalf("reads=%d writes=%d error=%v", reads.Load(), writes.Load(), err)
			}
		})
	}
}

func TestForgejoPR_Readback(t *testing.T) {
	const created = `{"number":7,"state":"open","merged":false,"head":{"ref":"feature","sha":"b"},"base":{"ref":"main","sha":"a"}}`
	const only = `[` + created + `]`
	receipt := pull{Number: 7, State: "open", Merged: new(bool)}
	receipt.Head.Ref, receipt.Head.SHA = "feature", "b"
	receipt.Base.Ref, receipt.Base.SHA = "main", "a"
	for _, tc := range []struct {
		name, list, detail string
		ok                 bool
	}{
		{"unchanged", only, created, true},
		{"extra_pr", `[` + created + `,{"number":8}]`, created, false},
		{"replaced", strings.Replace(only, "7", "8", 1), strings.Replace(created, "7", "8", 1), false},
		{"wrong_number", only, strings.Replace(created, "7", "8", 1), false},
		{"base_moved", only, strings.Replace(created, `"a"`, `"c"`, 1), false},
		{"merged", only, strings.Replace(created, "false", "true", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /git/commits/b", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"sha":"b","parents":[{"sha":"a"}]}`)
			})
			mux.HandleFunc("GET /pulls", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.list)
			})
			mux.HandleFunc("GET /pulls/7", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.detail)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			pr := Trigger{Branch: "feature", BaseBranch: "main", HeadSHA: "b"}
			parent, err := d.verifyOpenPR(t.Context(), d.endpoint.APIBaseURL, pr, &receipt)
			if tc.ok && (err != nil || parent != "a") || !tc.ok && !errors.Is(err, ErrVerification) {
				t.Fatalf("parent=%q err=%v", parent, err)
			}
		})
	}
}

func TestRunArtifactInventory(t *testing.T) {
	const report = `{"id":7,"name":"report","size_in_bytes":24,"expired":false}`
	for _, tc := range []struct {
		name, response string
		want           []string
		valid          bool
	}{
		{"empty", `[]`, nil, true},
		{"null", `null`, nil, false},
		{"unexpected", `[` + report + `]`, nil, false},
		{"available", `[` + report + `]`, []string{"report"}, true},
		{"missing", `[]`, []string{"report"}, false},
		{"duplicate", `[` + report + `,` + report + `]`, []string{"report", "other"}, false},
		{"same ID under another name", `[` + report + `,` + strings.Replace(report, "report", "other", 1) + `]`, []string{"report", "other"}, false},
		{"expired", `[` + strings.Replace(report, "false", "true", 1) + `]`, []string{"report"}, false},
		{"empty report", `[` + strings.Replace(report, "24", "0", 1) + `]`, []string{"report"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /artifacts", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.response)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			_, err := d.verifyRunArtifacts(t.Context(), d.endpoint.APIBaseURL+"/artifacts", tc.want)
			if (err == nil) != tc.valid {
				t.Fatalf("unexpected inventory verdict: %v", err)
			}
		})
	}
}

func TestMergeReviewedStopsOnMovementOrUncertainWrite(t *testing.T) {
	const request = `{"iid":1,"sha":"reviewed","source_branch":"development","target_branch":"main","state":"opened","detailed_merge_status":"mergeable"}`
	for _, tc := range []struct {
		name, current string
		writes        int32
	}{
		{"moved", strings.Replace(request, "reviewed", "changed", 1), 0},
		{"blocked", strings.Replace(request, "mergeable", "conflict", 1), 0},
		{"uncertain", request, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/2/merge_requests", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "["+request+"]")
			})
			mux.HandleFunc("GET /projects/2/merge_requests/1", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.current)
			})
			mux.HandleFunc("PUT /projects/2/merge_requests/1/merge", func(w http.ResponseWriter, r *http.Request) {
				writes.Add(1)
				var body struct {
					SHA string `json:"sha"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.SHA != "reviewed" {
					t.Error("merge not bound to reviewed SHA")
				}
				w.WriteHeader(http.StatusBadGateway)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			_, err := d.MergeReviewed(t.Context(), Repo{ID: 2}, Trigger{HeadSHA: "reviewed", Branch: "development", BaseBranch: "main"})
			if err == nil || writes.Load() != tc.writes {
				t.Fatalf("merge attempts=%d err=%v", writes.Load(), err)
			}
		})
	}
}

func TestMissingRegistryRefusal(t *testing.T) {
	const diagnostic = "ERROR: missing required secrets:\n  - RELEASE_REGISTRY_TOKEN\n"
	if !missingRegistryOnly(diagnostic) {
		t.Fatal("expected registry-only refusal")
	}
	for _, extra := range []string{"- RELEASE_TOKEN", "acceptance-present-not-a-credential", "Checkout layer helpers at the caller's pin"} {
		if missingRegistryOnly(diagnostic + extra) {
			t.Errorf("accepted unsafe refusal with %s", extra)
		}
	}
	task, idle := int64(7), int64(0)
	labels := []string{"restricted"}
	jobs := []forgeJob{
		{ID: 1, Attempt: 1, Name: "prepare-release-missing-secret", Run: 4, Task: &task, Status: conclusionFailure},
		{ID: 2, Name: "Check: release settings", Run: 4, Task: &task, Attempt: 1, Status: conclusionFailure, Labels: labels},
		{ID: 3, Attempt: 1, Name: "Prepare: changelog", Run: 4, Task: &idle, Status: jobSkipped, Labels: labels},
	}
	if id, err := settingsJob(jobs, "4", labels); err != nil || id != 2 {
		t.Fatalf("settings: %d %v", id, err)
	}
	for _, other := range []*int64{nil, &task} {
		jobs[2].Task = other
		if _, err := settingsJob(jobs, "4", labels); err == nil {
			t.Fatal("accepted missing or nonzero downstream task")
		}
	}
}

func TestForgejoRequestRefusal(t *testing.T) {
	const reason = "signature is valid but signer is not in allowed_signers"
	const prepare = "Prepare: release commit and tag"
	for _, admitted := range []string{"Release request signature verified", "Release request validated WITHOUT signature verification"} {
		trace := admitted + "\n" + reason
		if releaseRefused(trace, prepare, reason) || !releaseRefused(trace, "Sign: files and images", reason) {
			t.Fatal("request admission must contradict only a request refusal")
		}
	}
	if !releaseRefused(reason, prepare, reason) || releaseRefused("other failure", prepare, reason) {
		t.Fatal("expected the exact request refusal")
	}
	const unsigned = "error: no signature found"
	const diagnostic = "verify-release-request: verify release request SSH signature: git tag failed\n" + unsigned
	if !releaseRefused(diagnostic, prepare, unsigned) || releaseRefused(unsigned, prepare, unsigned) ||
		releaseRefused("Release request signature verified\n"+diagnostic, prepare, unsigned) {
		t.Fatal("unsigned tag denial must come from the request verifier without admission")
	}
}

func TestForgejoReleaseCheckpointRequiresPreparation(t *testing.T) {
	labels := []string{"restricted-v2"}
	jobs := releaseAttempts{}
	for i, name := range []string{"Check: release settings", "Check: release API token", "Prepare: version plan",
		"Prepare: changelog", "Prepare: version", prepareReleaseCommit, "Prepare: release", "release-checkpoint",
		"Build: release files", "Publish: signed release", releaseSummary} {
		id := int64(i + 1)
		job := forgeJob{ID: id, Attempt: 1, Name: name, Labels: labels, Task: new(id), Status: conclusionSuccess}
		switch name {
		case "release-checkpoint":
			job.Status = forgejoRunning
		case "Build: release files", "Publish: signed release", releaseSummary:
			job.Status, job.Task = "blocked", new(int64)
			if name == releasePublisher {
				job.Labels, job.Needs = nil, []string{"prepare", "build"}
			}
		}
		jobs[name] = job
	}
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterPreparation); err != nil {
		t.Fatal(err)
	}
	placeholder := jobs[releasePublisher]
	build := jobs[releaseFileBuild]
	completed := build
	completed.Status, completed.Task = conclusionSuccess, new(completed.ID)
	jobs[releaseFileBuild] = completed
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterBuild); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted publisher without checkpoint dependency")
	}
	held := placeholder
	held.Needs = []string{"prepare", "build", "release-checkpoint"}
	jobs[releasePublisher] = held
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterBuild); err != nil {
		t.Fatal(err)
	}
	t.Run("npm", func(t *testing.T) {
		npm := maps.Clone(jobs)
		version := npm["Prepare: version"]
		delete(npm, version.Name)
		version.Name = "Prepare: version (node, npm)"
		npm[version.Name] = version
		for i, name := range []string{"Check: packages", "Publish: package"} {
			npm[name] = forgeJob{ID: int64(21 + i), Attempt: 1, Name: name, Labels: labels, Status: "blocked", Task: new(int64)}
		}
		if err := npm.stoppedAt(forgejoRunning, labels, AfterNPMBuild); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Check: packages", "Publish: package"} {
			early := maps.Clone(npm)
			job := early[name]
			job.Status, job.Task = forgejoCancelled, new(job.ID)
			early[name] = job
			if err := early.stoppedAt(forgejoRunning, labels, AfterNPMBuild); !errors.Is(err, ErrVerification) {
				t.Fatalf("accepted dispatched %s", name)
			}
			delete(early, name)
			if err := early.stoppedAt(forgejoRunning, labels, AfterNPMBuild); !errors.Is(err, ErrVerification) {
				t.Fatalf("accepted missing %s", name)
			}
		}
	})
	jobs[releaseFileBuild] = build
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterBuild); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted post-build checkpoint without a completed build")
	}
	jobs[releasePublisher] = forgeJob{ID: placeholder.ID, Status: "blocked", Task: new(int64)}
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterPreparation); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a publication placeholder without its dependencies")
	}
	jobs[releasePublisher] = placeholder
	delete(jobs, "Check: release API token")
	if err := jobs.stoppedAt(forgejoRunning, labels, AfterPreparation); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a release checkpoint without the API token check")
	}
}

func TestForgejoReleasePublicationExpansion(t *testing.T) {
	labels := []string{"restricted-v2"}
	placeholder := forgeJob{ID: 10, Task: new(int64), Status: "blocked"}
	jobs := releaseAttempts{}
	for i, name := range []string{releasePublisher, "Check: signing settings", "Build: release hand-off", "Sign: files and images", "Publish: release", releaseSummary} {
		id := int64(i + 12)
		job := forgeJob{ID: id, Name: name, Labels: labels, Task: new(id), Status: conclusionSuccess}
		if name == releasePublisher {
			job.Labels = nil
		}
		jobs[name] = job
	}
	if err := jobs.checkPublication(placeholder, labels); err != nil {
		t.Fatal(err)
	}
	caller := jobs[releasePublisher]
	for _, invalid := range []forgeJob{placeholder, {ID: caller.ID, Task: caller.Task, Labels: labels, Status: conclusionSuccess}} {
		jobs[releasePublisher] = invalid
		if !errors.Is(jobs.checkPublication(placeholder, labels), ErrVerification) {
			t.Fatal("accepted unexpanded or runner-bound caller")
		}
	}
	jobs[releasePublisher] = caller
	delete(jobs, "Build: release hand-off")
	if !errors.Is(jobs.checkPublication(placeholder, labels), ErrVerification) {
		t.Fatal("accepted missing publication hand-off")
	}
}

func TestForgejoRefusedRequestCaller(t *testing.T) {
	labels := []string{"restricted-v2"}
	const build, publish = "Build: release files", "Publish: signed release"
	jobs := make([]forgeJob, 0, 10)
	for i, name := range []string{"Check: release settings", "Check: release API token", "Prepare: version plan",
		"Prepare: changelog", "Prepare: version", "Summary: release", prepareReleaseCommit, "Prepare: release", build, publish} {
		id := int64(i + 1)
		job := forgeJob{ID: id, Run: 7, Attempt: 1, Name: name, Labels: labels, Task: new(id), Status: conclusionSuccess}
		switch name {
		case prepareReleaseCommit:
			job.Status = conclusionFailure
		case "Prepare: release", publish:
			job.Status, job.Labels = conclusionFailure, nil
		case build:
			job.Status, job.Task = jobSkipped, new(int64)
		}
		jobs = append(jobs, job)
	}
	caller := &jobs[len(jobs)-1]
	caller.Needs = []string{"prepare", "build"}
	check := func(rows []forgeJob) error {
		_, err := refusalJob(rows, "7", labels, prepareReleaseCommit, []string{build, publish})

		return err
	}
	if err := check(jobs); err != nil {
		t.Fatal(err)
	}
	sign := forgeJob{ID: 11, Run: 7, Attempt: 1, Name: "Sign: files and images", Labels: labels, Task: new(int64(11)), Status: conclusionFailure}
	if check(append(slices.Clone(jobs), sign)) == nil {
		t.Fatal("accepted a signing task behind the caller")
	}
	caller.Labels = labels
	if check(jobs) == nil {
		t.Fatal("accepted a routed publication caller")
	}
	caller.Labels, caller.Needs = nil, []string{"sign"}
	if check(jobs) == nil {
		t.Fatal("accepted an expanded publication caller")
	}
}

func TestForgejoReleaseRefusal(t *testing.T) {
	task, idle := int64(7), int64(0)
	labels := []string{"restricted"}
	const signer, publisher = "Sign: files and images", "Publish: release"
	jobs := []forgeJob{
		{ID: 1, Attempt: 1, Name: signer, Run: 4, Task: &task, Status: conclusionFailure, Labels: labels},
		{ID: 2, Attempt: 1, Name: publisher, Run: 4, Task: &idle, Status: jobSkipped, Labels: labels},
	}
	check := func(rows []forgeJob) bool {
		job, err := refusalJob(rows, "4", labels, signer, []string{publisher})

		return err == nil && job.ID == 1
	}
	if !check(jobs) || check(jobs[:1]) || check([]forgeJob{jobs[0], jobs[1], jobs[0]}) {
		t.Fatal("expected exactly one rejecting signer and a withheld publisher")
	}
	jobs[1].ID = jobs[0].ID
	if check(jobs) {
		t.Fatal("accepted the same job ID as both signer and publisher")
	}
	jobs[1].ID = 2
	jobs[1].Task = &task
	if check(jobs) {
		t.Fatal("accepted a dispatched publisher marked skipped")
	}
}

func TestSnapshotRejectsSeedPipelines(t *testing.T) {
	const api = `{"id":42,"ref":"main","source":"api","sha":"base"}`
	const seed = `{"id":41,"ref":"main","source":"push","sha":"base"}`
	request := RunResult{ID: "42", HeadSHA: "base"}
	for _, tc := range []struct {
		name, body string
		run        RunResult
		ok         bool
	}{
		{"empty before request", `[]`, RunResult{}, true},
		{"missing inventory", `null`, RunResult{}, false},
		{"seed before request", `[` + seed + `]`, RunResult{}, false},
		{"only request", `[` + api + `]`, request, true},
		{"late seed", `[` + api + `,` + seed + `]`, request, false},
		{"other request", `[` + api + `]`, RunResult{ID: "43", HeadSHA: "base"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /pipelines", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.body)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			err := d.checkSnapshotParents(t.Context(), d.endpoint.APIBaseURL, tc.run)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrVerification) {
				t.Fatalf("unexpected snapshot inventory result: %v", err)
			}
		})
	}
}

func TestSnapshotRequestAcknowledgement(t *testing.T) {
	const response = `{"id":42,"ref":"main","source":"api","sha":"base","status":"success"}`
	for from, to := range map[string]string{"42": "0", "main": "other", "api": "push", "base": "head"} {
		t.Run(from, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /projects/2/pipeline", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, strings.Replace(response, from, to, 1))
			})
			mux.HandleFunc("/", func(_ http.ResponseWriter, _ *http.Request) {
				t.Error("attempted to observe or cancel an unverified dispatch")
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			if _, err := d.requestMain(t.Context(), Repo{ID: 2}, "base", nil); !errors.Is(err, ErrVerification) {
				t.Fatalf("accepted mismatched pipeline: %v", err)
			}
		})
	}
}

func TestGitLabPolicyProjectPackages(t *testing.T) {
	for _, tc := range []struct {
		name, body, header, value string
		status                    int
		want                      error
	}{
		{"empty", `[]`, "X-Total", "0", http.StatusOK, nil},
		{"unrelated package", `[{"name":"other","package_type":"npm"}]`, "", "", http.StatusOK, ErrVerification},
		{"missing inventory", `null`, "", "", http.StatusOK, ErrVerification},
		{"truncated", `[`, "", "", http.StatusOK, ErrVerification},
		{"trailing data", `[] {}`, "", "", http.StatusOK, ErrVerification},
		{"next page", `[]`, "X-Next-Page", "2", http.StatusOK, ErrVerification},
		{"next link", `[]`, "Link", `</projects/2/packages?page=2>; rel="next"`, http.StatusOK, ErrVerification},
		{"nonzero total", `[]`, "X-Total", "1", http.StatusOK, ErrVerification},
		{"partial", `[]`, "", "", http.StatusPartialContent, ErrHTTPStatus},
		{"unavailable", `[]`, "", "", http.StatusServiceUnavailable, ErrHTTPStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/2/releases", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[{"tag_name":"v0.0.0-sentinel","description":"original"}]`)
			})
			mux.HandleFunc("GET /projects/2/packages", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "" {
					t.Error("expected unfiltered project package inventory")
				}
				if tc.header != "" {
					w.Header().Set(tc.header, tc.value)
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			if err := d.VerifyPolicyWrites(t.Context(), Repo{ID: 2}); !errors.Is(err, tc.want) {
				t.Fatalf("VerifyPolicyWrites: got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGitLabScanFinding(t *testing.T) {
	const finding = `{"project":{"id":12},"uuid":"server-id","report_type":"container_scanning","severity":"Critical","scanner":{"external_id":"trivy"},"location":{"image":"expected","operating_system":"unknown","dependency":{"package":{"name":"log4j-core"},"version":"2.14.1"}},"identifiers":[{"external_type":"cve","external_id":"CVE-2021-44228"}]}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/12/vulnerability_findings", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("report_type") != "container_scanning" || query.Get("scope") != "all" || query.Get("per_page") != "100" {
			t.Error("wrong findings scope")
		}
		switch query.Get("pipeline_id") {
		case "21":
			if query.Get("page") == "1" {
				w.Header().Set("X-Next-Page", "2")
				_, _ = fmt.Fprintf(w, "[%s,%s]", strings.Replace(finding, "expected", "other", 1), strings.Replace(finding, "12", "13", 1))

				return
			}
			_, _ = fmt.Fprintf(w, "[%s]", finding)
		case "22":
			w.WriteHeader(http.StatusForbidden)
		case "23":
			_, _ = fmt.Fprintf(w, "[%s]", strings.Replace(finding, "server-id", "", 1))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	if uuid, err := driver.ScanFinding(t.Context(), 12, "21", "expected"); err != nil || uuid != "server-id" {
		t.Fatalf("finding: %s %v", uuid, err)
	}
	for id, want := range map[string]error{"22": ErrUnsupported, "23": ErrVerification} {
		if _, err := driver.ScanFinding(t.Context(), 12, id, "expected"); !errors.Is(err, want) {
			t.Fatalf("pipeline %s: %v", id, err)
		}
	}
}

func TestGitLabReleaseLock(t *testing.T) {
	for _, tc := range []struct {
		body                   string
		queued, ready, invalid bool
	}{
		{`{"name":"release","status":"waiting_for_resource"}`, true, true, false},
		{`{"name":"release","status":"created"}`, true, false, false},
		{`{"name":"release","status":"waiting_for_resource","downstream_pipeline":{"project_id":2,"id":5,"sha":"abc"}}`, true, false, true},
		{`{"name":"release","downstream_pipeline":{"project_id":2,"id":5,"sha":"abc"}}`, false, true, false},
		{`{"name":"release","downstream_pipeline":{"project_id":2,"id":5,"sha":"other"}}`, false, false, true},
	} {
		var bridge releaseBridge
		if err := json.Unmarshal([]byte(tc.body), &bridge); err != nil {
			t.Fatal(err)
		}
		ready, err := bridge.observe(Repo{ID: 2}, "abc", tc.queued)
		if ready != tc.ready || (err != nil) != tc.invalid {
			t.Fatalf("%s: ready=%v err=%v", tc.body, ready, err)
		}
	}
	jobs := []handoffJob{{Name: "prepared", Status: conclusionSuccess}, {Name: "publication-gate", ID: 5, Status: gitlabManual}}
	if id, err := gateID(jobs); err != nil || id != 5 {
		t.Fatal("missing blocking job")
	}
	jobs[1].Optional = true
	if _, err := gateID(jobs); err == nil {
		t.Fatal("optional gate cannot prove serialization")
	}
}

func TestGitLabJobTokenPolicy(t *testing.T) {
	for _, body := range []string{
		`{"data":{"ciJobTokenScopeUpdatePolicies":{"errors":[]}}}`,
		`{"data":{"ciJobTokenScopeUpdatePolicies":{"errors":["rejected"]}}}`,
		`{"errors":[{"message":"unknown field"}]}`,
		`{"data":{}}`,
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /projects/2/job_token_scope", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"inbound_enabled":true}`) })
		mux.HandleFunc("POST /api/graphql", func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				Variables map[string]string `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Variables["project"] != "lab/fci-control" {
				t.Error("wrong project scope")
			}
			_, _ = fmt.Fprint(w, body)
		})
		d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		d.endpoint.WebBaseURL = d.endpoint.APIBaseURL
		err := d.RestrictJobToken(t.Context(), Repo{ID: 2, Name: "fci-control", Owner: "lab"})
		if (err == nil) != strings.Contains(body, `"errors":[]`) {
			t.Fatalf("%s: %v", body, err)
		}
	}
}

func TestForgejoOwnerPackageCleanup(t *testing.T) {
	mux := http.NewServeMux()
	var removed atomic.Bool
	mux.HandleFunc("/packages/lab/npm/{name}/0.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "@lab/fci-module-42" {
			t.Error("wrong package scope")
		}
		if removed.Load() {
			http.NotFound(w, r)

			return
		}
		if r.Method == http.MethodDelete {
			removed.Store(true)
			w.WriteHeader(http.StatusNoContent)

			return
		}
		_, _ = fmt.Fprint(w, `{"name":"@lab/fci-module-42","version":"0.1.0"}`)
	})
	driver := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	repo := Repo{Owner: "lab", ID: 42}
	if err := driver.NPMPackage(repo).Remove(t.Context()); err != nil || !removed.Load() {
		t.Fatalf("owner package not removed: %v", err)
	}
	if err := driver.NPMPackage(repo).Remove(t.Context()); err != nil {
		t.Fatalf("repeat cleanup: %v", err)
	}
}

func TestGitLabProjectPackage(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/packages", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("package_type") != "npm" {
			t.Error("missing ecosystem")
		}
		_, _ = fmt.Fprint(w, `[{"name":"fci-module-42-extra","version":"0.1.0"},{"name":"fci-module-42","version":"0.1.1"}]`)
	})
	driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	if found, err := driver.HasNPM(t.Context(), Repo{ID: 42}); err != nil || found {
		t.Fatalf("accepted another package or version: %v", err)
	}
}

func TestGitLabOverrideDenial(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		ok      bool
	}{
		{400, "Insufficient permissions to set pipeline variables", true},
		{403, "pipeline variables not allowed", true},
		{403, "authentication failed", false},
		{400, "invalid ref", false},
		{201, "pipeline variables accepted", false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /projects/42/pipeline", func(w http.ResponseWriter, r *http.Request) {
			var data struct {
				Ref       string `json:"ref"`
				Variables []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil || data.Ref != "release-request/v0.0.1" || len(data.Variables) != 1 || data.Variables[0].Key != "CI_CONFIG_PATH" || data.Variables[0].Value != ".gitlab-ci.yml" {
				t.Error("wrong override request")
			}
			http.Error(w, tc.message, tc.status)
		})
		driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		if err := driver.VerifyOverrideRefusal(t.Context(), Repo{ID: 42}); (err == nil) != tc.ok {
			t.Fatalf("%d: %v", tc.status, err)
		}
	}
}

func TestBuilderRegistrationRejectsUnknownProfile(t *testing.T) {
	for _, description := range []string{"", "lab-gitlab-runner-unknown"} {
		builder := builderRegistration{ID: 7, Description: description, Status: "online", Paused: new(bool)}
		if builder.active("unknown") {
			t.Errorf("accepted unknown profile with description %q", description)
		}
	}
}

func TestGitLabProjectBuilder(t *testing.T) {
	for _, tc := range []struct {
		response string
		ok       bool
	}{
		{`[{"id":7,"description":"lab-gitlab-runner-kaniko-userns","status":"online","paused":false}]`, true},
		{`[]`, false},
		{`[{"id":7,"description":"foreign","status":"online","paused":false}]`, false},
		{`[{"id":7,"description":"lab-gitlab-runner-kaniko-userns","status":"online"}]`, false},
		{`[{"id":7,"description":"lab-gitlab-runner-kaniko-userns","status":"offline","paused":false}]`, false},
		{`[{"id":7,"description":"lab-gitlab-runner-kaniko-userns","status":"online","paused":true}]`, false},
		{`[{"id":7,"description":"lab-gitlab-runner-kaniko-userns","status":"online","paused":false},{"id":8,"status":"online"}]`, false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /projects/42/runners", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("tag_list") != "lab-builder" {
				t.Error("did not use the advertised builder tag")
			}
			_, _ = fmt.Fprint(w, tc.response)
		})
		d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		d.endpoint.Runners = labcontract.Runners{
			{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "kaniko-userns", Exclusive: true, Tags: []string{"lab-builder"}},
		}
		id, err := d.ProjectBuilder(t.Context(), Repo{ID: 42})
		if (err == nil) != tc.ok || tc.ok && id != 7 {
			t.Fatalf("registrations %s: id=%d err=%v", tc.response, id, err)
		}
	}
}

func TestGitLabBuildahProbe(t *testing.T) {
	const active = `{"id":12,"description":"lab-gitlab-runner-privileged","status":"online","paused":false}`
	for _, tc := range []struct {
		name, registrations    string
		before, probe, profile int64
		ok                     bool
	}{
		{"matching", active, 12, 12, 12, true},
		{"wrong_probe", active, 12, 13, 12, false},
		{"wrong_profile", active, 12, 12, 13, false},
		{"replaced", active, 11, 12, 12, false},
		{"ambiguous", active + "," + active, 12, 12, 12, false},
		{"missing", "", 12, 12, 12, false},
		{"kaniko", `{"id":12,"description":"lab-gitlab-runner-kaniko-userns","status":"online","paused":false}`, 12, 12, 12, false},
		{"paused", `{"id":12,"description":"lab-gitlab-runner-privileged","status":"online","paused":true}`, 12, 12, 12, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/runners", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("tag_list") != "lab-buildah" {
					t.Error("did not use the advertised privileged tag")
				}
				_, _ = fmt.Fprintf(w, "[%s]", tc.registrations)
			})
			mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `[
					{"id":8,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"name":"Restricted job profile","status":"success","runner":{"id":%d},"tag_list":["lab-buildah"]},
					{"id":9,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"name":"buildah-probe","status":"success","runner":{"id":%d},"tag_list":["lab-buildah"]}]`, tc.profile, tc.probe)
			})
			mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "BUILDAH_RUN_OK:abc")
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			d.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfileKanikoUserns, Exclusive: true, Tags: []string{"lab-kaniko"}},
				{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfilePrivileged, Exclusive: true, Tags: []string{"lab-buildah"}},
			}
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
			err := d.VerifyBuildahProbe(t.Context(), run, tc.before, "BUILDAH_RUN_OK:abc")
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrVerification) {
				t.Fatalf("Buildah assignment: %v", err)
			}
		})
	}
}

func TestGitLabBuildahRelease(t *testing.T) {
	// Keep the observed inventory independent of releaseRoutes.
	var jobs []checkJob
	add := func(name string, runner int64, tag string) {
		var job checkJob
		job.Name, job.Status, job.ID = name, "success", int64(len(jobs)+1)
		job.Runner.ID, job.Tags = runner, []string{tag}
		job.Pipeline.ID, job.Pipeline.SHA, job.Commit.ID = 8, "abc", "abc"
		jobs = append(jobs, job)
	}
	for _, name := range []string{"Check: consumer checks", "Build: go", "Build: release files", "Images: build (amd64)"} {
		add(name, 12, "lab-buildah")
	}
	for _, name := range []string{
		"Sign: files and images", "Check: signing access", "Check: publishing access", "Check: release request",
		"Check: registry access", "Prepare: changelog", "Prepare: release commit and tag", "Images: plan",
		"Images: publish", "Promote: images", "Publish: release", "Publish: tidy up", "Summary: release",
	} {
		add(name, 7, "ordinary")
	}
	for _, tc := range []struct {
		name            string
		before, current int64
		change          func([]checkJob)
	}{
		{"matching", 12, 12, nil},
		{"replaced before jobs", 11, 12, nil},
		{"replaced after jobs", 12, 13, nil},
		{"missing registration", 0, 12, nil},
		{"consumer checks", 12, 12, func(j []checkJob) { j[0].Runner.ID = 99 }},
		{"go", 12, 12, func(j []checkJob) { j[1].Runner.ID = 99 }},
		{"files", 12, 12, func(j []checkJob) { j[2].Runner.ID = 99 }},
		{"image", 12, 12, func(j []checkJob) { j[3].Runner.ID = 99 }},
		{"signer", 12, 12, func(j []checkJob) { j[4].Runner.ID = 12 }},
		{"kaniko", 12, 12, func(j []checkJob) { j[3].Tags = []string{"lab-kaniko"} }},
		{"duplicate ID", 12, 12, func(j []checkJob) { j[3].ID = j[2].ID }},
		{"wrong child", 12, 12, func(j []checkJob) { j[3].Pipeline.ID = 7 }},
		{"wrong revision", 12, 12, func(j []checkJob) { j[3].Commit.ID = "other" }},
		{"optional", 12, 12, func(j []checkJob) { j[3].Optional = true }},
		{"missing", 12, 12, func(j []checkJob) {
			j[3].Name = "Summary: release failed"
			j[3].Status = jobSkipped
			j[3].Runner.ID = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := slices.Clone(jobs)
			if tc.change != nil {
				tc.change(rows)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines/7/bridges", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[{"name":"release","downstream_pipeline":{"id":8,"project_id":42,"sha":"abc","status":"success"}}]`)
			})
			mux.HandleFunc("GET /projects/42/pipelines/8/jobs", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("include_retried") != "true" {
					t.Error("missing attempt history")
				}
				if err := json.NewEncoder(w).Encode(rows); err != nil {
					t.Error(err)
				}
			})
			mux.HandleFunc("GET /projects/42/runners", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("tag_list") != "lab-buildah" {
					t.Error("wrong registration lookup")
				}
				_, _ = fmt.Fprintf(w, `[{"id":%d,"description":"lab-gitlab-runner-privileged","status":"online","paused":false}]`, tc.current)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			d.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{"ordinary"}},
				{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: "privileged", Exclusive: true, Tags: []string{"lab-buildah"}},
			}
			run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc", Conclusion: conclusionSuccess}
			id, err := d.VerifiedBuildahReleaseBuild(t.Context(), run, tc.before)
			if tc.name == "matching" {
				if err != nil || id != 3 {
					t.Fatalf("release files job=%d: %v", id, err)
				}
			} else if !errors.Is(err, ErrVerification) || id != 0 {
				t.Fatalf("expected refusal, job=%d: %v", id, err)
			}
		})
	}
}

func TestGitLabBuilderAssignments(t *testing.T) {
	run := RunResult{ID: "17", HeadSHA: "head"}
	build := []string{"lab-builder"}
	jobs := make([]checkJob, 2)
	for i := range jobs {
		job := &jobs[i]
		job.ID, job.Status = int64(i+1), conclusionSuccess
		job.Pipeline.ID, job.Pipeline.SHA, job.Commit.ID = 17, run.HeadSHA, run.HeadSHA
	}
	jobs[0].Name, jobs[0].Tags = "builder", build
	jobs[1].Name, jobs[1].Tags = "ordinary", []string{}
	for _, tc := range []struct {
		builder, ordinary int64
		ok                bool
	}{{7, 8, true}, {9, 8, false}, {7, 7, false}} {
		jobs[0].Runner.ID, jobs[1].Runner.ID = tc.builder, tc.ordinary
		id, err := builderAssignments(jobs, run, 7, []string{}, build)
		if (err == nil) != tc.ok || tc.ok && id != tc.ordinary {
			t.Fatalf("assignments %+v: id=%d err=%v", tc, id, err)
		}
	}
}

func TestGitLabTaggedBuildPool(t *testing.T) {
	ep := labcontract.Endpoint{Runners: labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{}},
		{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: "privileged", Exclusive: true, Tags: []string{"privileged"}},
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "kaniko-userns", Exclusive: true, Tags: []string{"build"}},
	}}
	if got := ReleaseBuildahTags(ep); !slices.Equal(got, []string{"privileged"}) {
		t.Fatalf("Buildah with untagged ordinary jobs: %v", got)
	}
	ep.Runners[1].Exclusive = false
	if ReleaseBuildahTags(ep) != nil {
		t.Fatal("accepted nonexclusive Buildah runner")
	}
	ep.Runners[1].Exclusive = true
	ep.Runners[0].Tags = []string{"privileged"}
	if ReleaseBuildahTags(ep) != nil {
		t.Fatal("signer could match privileged route")
	}
	ep.Runners[0].Tags = []string{}
	for _, kind := range []string{"go", "container", "base"} {
		if got := BuildTags(ep, kind); len(got) != 1 || got[0] != "build" {
			t.Fatalf("%s build tags: %v", kind, got)
		}
		if got := restrictedRunnerTags(ep); got == nil || len(got) != 0 {
			t.Fatalf("ordinary route changed: %v", got)
		}
	}
	ep.Runners[0].Tags = []string{"ordinary"}
	ep.Runners[0].Exclusive = true
	ep.Runners[2].Exclusive = false
	for _, pools := range []labcontract.Runners{ep.Runners, ep.Runners[:2]} {
		ep.Runners = pools
		for _, kind := range []string{"base", "container"} {
			if got := BuildTags(ep, kind); got != nil {
				t.Fatalf("%s accepted fallback: %v", kind, got)
			}
		}
	}
	if got := BuildTags(ep, "go"); len(got) != 1 || got[0] != "ordinary" {
		t.Fatalf("file-only build tags: %v", got)
	}
}

func TestGitLabSnapshotRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include_retried") != "true" {
			t.Error("attempt history omitted")
		}
		_, _ = fmt.Fprint(w, `[{"name":"Snapshot: build app amd64","id":9,"status":"success","runner":{"id":12},"tag_list":[],
			"pipeline":{"id":7,"sha":"main-sha"},"commit":{"id":"main-sha"}}]`)
	})
	driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	driver.endpoint.Runners = labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{}},
	}
	if tags := driver.snapshotTags("Snapshot: collect"); tags == nil || len(tags) != 0 {
		t.Fatal("declared untagged route lost")
	}
	if _, err := driver.snapshotJobs(t.Context(), driver.endpoint.APIBaseURL, "7", "main-sha", "Snapshot: build app amd64"); !errors.Is(err, ErrVerification) {
		t.Fatalf("untagged job substituted for a missing builder: %v", err)
	}
}

func TestGitLabSnapshotControls(t *testing.T) {
	const build = `{"id":11,"name":"build-control","status":"success","runner":{"id":12},"tag_list":[],
		"pipeline":{"id":7,"sha":"main-sha"},"commit":{"id":"main-sha"}}`
	const publish = `{"id":13,"name":"publisher-control","status":"success","runner":{"id":12},"tag_list":[],
		"pipeline":{"id":7,"sha":"main-sha"},"commit":{"id":"main-sha"}}`
	for _, tc := range []struct {
		name, jobs string
		ok         bool
	}{
		{"both controls", build + "," + publish, true},
		{"missing publisher", build, false},
		{"other pipeline", build + "," + strings.Replace(publish, `"id":7`, `"id":8`, 1), false},
		{"snapshot checkout instead of request", build + "," + strings.ReplaceAll(publish, "main-sha", "source-sha"), false},
		{"skipped build", strings.Replace(build, "success", "skipped", 1) + "," + publish, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/3/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, "[%s]", tc.jobs)
			})
			driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			driver.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{}},
			}
			err := driver.VerifySnapshotControls(t.Context(), Repo{ID: 3}, RunResult{ID: "7", HeadSHA: "main-sha"})
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrVerification) {
				t.Fatalf("unexpected control result: %v", err)
			}
		})
	}
}

func TestGitLabReleaseRouting(t *testing.T) {
	jobs := make([]handoffJob, 0, 11)
	for _, name := range []string{
		"Prepare: release commit and tag", "Build: release files", "Sign: files and images", "Publish: release",
		"Check: signing access", "Check: publishing access", "Check: release request", "Prepare: changelog",
		"Summary: release", "Check: consumer checks", "Build: go",
	} {
		job := handoffJob{ID: int64(len(jobs) + 1), Name: name, Status: "success", Tags: []string{"amd64", "restricted"}}
		job.Runner.ID = 123
		jobs = append(jobs, job)
	}
	tags := []string{"restricted", "amd64"}
	build := []string{"kaniko-userns"}
	for i := range jobs {
		if jobs[i].Name == "Check: consumer checks" || jobs[i].Name == "Build: go" {
			jobs[i].Tags, jobs[i].Runner.ID = build, 124
		}
	}
	if checkReleaseJobs(jobs, tags, build, "go") == nil {
		t.Fatal("file build on signer pool accepted")
	}
	jobs[1].Tags = build
	if checkReleaseJobs(jobs, tags, build, "go") == nil {
		t.Fatal("same registration served both ordinary and exclusive jobs")
	}
	jobs[1].Runner.ID = 124
	if err := checkReleaseJobs(jobs, tags, build, "go"); err != nil {
		t.Fatal(err)
	}
	if err := checkBuilderIdentity(jobs, 124, build); err != nil {
		t.Fatal(err)
	}
	unlisted := slices.Clone(jobs)
	unlisted[1].Runner.ID = 125
	if checkBuilderIdentity(unlisted, 124, build) == nil {
		t.Fatal("builder with the right tags but wrong registration accepted")
	}
	extra := handoffJob{ID: 90, Name: "Build: unplanned", Tags: []string{}, Status: conclusionSuccess}
	extra.Runner.ID = 124
	if checkReleaseJobs(append(slices.Clone(jobs), extra), tags, build, "go") == nil {
		t.Fatal("unplanned untagged job on builder accepted")
	}
	retry := jobs[2]
	retry.ID, retry.Status = 55, "failed"
	if checkReleaseJobs(append(slices.Clone(jobs), retry), tags, build, "go") == nil {
		t.Fatal("successful signer masked a failed attempt")
	}
	duplicate := slices.Clone(jobs)
	duplicate[3].ID = duplicate[2].ID
	if checkReleaseJobs(duplicate, tags, build, "go") == nil {
		t.Fatal("same job counted for signing and publishing")
	}
	if checkReleaseJobs(jobs, tags, build, "container") == nil {
		t.Fatal("missing image jobs accepted")
	}
	jobs[2].Runner.ID = 0
	if checkReleaseJobs(jobs, tags, build, "go") == nil {
		t.Fatal("signer without runner accepted")
	}
	jobs[2].Runner.ID = 123
	jobs[2].Tags = []string{"privileged"}
	if checkReleaseJobs(jobs, tags, build, "go") == nil {
		t.Fatal("unexpected signer route accepted")
	}
}

func TestGitLabUnsignedHandoff(t *testing.T) {
	const childJob = `"pipeline":{"id":8,"sha":"abc"},"commit":{"id":"abc"}`
	for _, tc := range []struct {
		name, sha, sign, publish, releases, signerJob string
		pass                                          bool
	}{
		{"blocked", "abc", "skipped", "created", "[]", childJob, true},
		{"wrong child", "other", "skipped", "created", "[]", childJob, false},
		{"parent job", "abc", "skipped", "created", "[]", strings.Replace(childJob, `"id":8`, `"id":7`, 1), false},
		{"wrong commit", "abc", "skipped", "created", "[]", strings.Replace(childJob, `"id":"abc"`, `"id":"def"`, 1), false},
		{"signer ran", "abc", "success", "created", "[]", childJob, false},
		{"publish ran", "abc", "skipped", "failed", "[]", childJob, false},
		{"release leaked", "abc", "skipped", "created", "[{}]", childJob, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines/7/bridges", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `[{"name":"release","downstream_pipeline":{"id":8,"project_id":42,"sha":%q,"status":"failed"}}]`, tc.sha)
			})
			mux.HandleFunc("GET /projects/42/pipelines/8/jobs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `[
					{%s,"name":"Build: release files","id":9,"runner":{"id":1},"status":"failed"},
					{%s,"id":10,"name":"Sign: files and images","status":%q},
					{%s,"id":11,"name":"Publish: release","status":%q}
				]`, childJob, tc.signerJob, tc.sign, childJob, tc.publish)
			})
			for _, path := range []string{"packages", "registry/repositories"} {
				mux.HandleFunc("GET /projects/{id}/"+path, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "[]") })
			}
			mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "refused") })
			mux.HandleFunc("GET /projects/42/releases", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "[]") })
			mux.HandleFunc("GET /projects/43/releases", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, tc.releases) })
			driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			got, err := driver.UnsignedHandoffEvidence(t.Context(), Repo{ID: 42, PublicationID: 43}, RunResult{HeadSHA: "abc", ID: "7"})
			if (err == nil) != tc.pass || tc.pass && got != "refused" {
				t.Fatalf("trace %q: %v", got, err)
			}
		})
	}
}

func (a testAPI) HTTP() *http.Client        { return a.client }
func (testAPI) Authorize(req *http.Request) { req.Header.Set("X-Test-Lab", "authorized") }

func localAPI(t *testing.T, forge labcontract.Forge, mux *http.ServeMux) labDriver {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Lab") != "authorized" {
			http.Error(w, "missing authorization", http.StatusUnauthorized)

			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	return labDriver{client: testAPI{server.Client()}, endpoint: labcontract.Endpoint{Forge: forge, APIBaseURL: server.URL}}
}

func TestGitLabProtectionAfterFirstCommit(t *testing.T) {
	for _, changed := range []bool{false, true} {
		mux := http.NewServeMux()
		var committed atomic.Bool
		const project = "/projects/2"
		mux.HandleFunc("POST "+project+"/deploy_keys", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"id":42}`) })
		mux.HandleFunc("POST "+project+"/repository/commits", func(w http.ResponseWriter, _ *http.Request) { committed.Store(true); w.WriteHeader(http.StatusCreated) })
		var patched atomic.Bool
		mux.HandleFunc("PATCH "+project+"/protected_branches/main", func(w http.ResponseWriter, _ *http.Request) { patched.Store(true); w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET "+project+"/protected_branches/main", func(w http.ResponseWriter, _ *http.Request) {
			key := 0
			if patched.Load() {
				key = 42
			}
			_, _ = fmt.Fprintf(w, `{"name":"main","allow_force_push":%t,"push_access_levels":[{"id":1,"deploy_key_id":%d}]}`, changed && committed.Load(), key)
		})
		d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		err := d.CheckBranchProtection(t.Context(), Repo{ID: 2, Name: "fci-control"}, "fixture", "")
		if !committed.Load() || (err != nil) != changed {
			t.Fatalf("changed=%v: %v", changed, err)
		}
	}
}

func TestPromotionJournalInventory(t *testing.T) {
	images := []Promotion{{Ref: "app@one", Final: "app:v1-go"}, {Ref: "app@two", Final: "app:v1-rust"}}
	const first = `{"version":2,"source_ref":"app@one","final_tag":"app:v1-go","final_existed":false}` + "\n"
	const second = `{"version":2,"source_ref":"app@two","final_tag":"app:v1-rust","final_existed":false}` + "\n"
	if err := checkJournal(second+first, images); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{first, first + first, first + second + second, first + strings.Replace(second, "two", "one", 1), first + strings.Replace(second, "false", "true", 1)} {
		if checkJournal(bad, images) == nil {
			t.Errorf("accepted wrong inventory: %s", bad)
		}
	}
}

func TestGitLabStagePromotionJournal(t *testing.T) {
	t.Parallel()
	images := make([]Promotion, 0, 2)
	for _, role := range []string{"go", "rust"} {
		images = append(images, Promotion{
			Ref: "src@new-" + role, Candidate: "src:staging-v0.0.2-" + role, Digest: "new-" + role,
			QAPointer: "dst:stage-qa-" + role, Previous: "old-" + role,
		})
	}
	const line = `{"version":2,"stage":"qa","source_ref":"src:staging-v0.0.2-ROLE@new-ROLE","candidate_tag":"src:staging-v0.0.2-ROLE","final_existed":false,"moving_tags":[{"tag":"dst:stage-qa-ROLE","previous_digest":"old-ROLE"}]}` + "\n"
	first := strings.ReplaceAll(line, "ROLE", "go")
	second := strings.ReplaceAll(line, "ROLE", "rust")
	if err := checkJournal(first+second, images); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"", first,
		strings.Replace(second, "old-rust", "new-rust", 1),
		strings.Replace(second, "old-rust", "old-go", 1),
		strings.Replace(second, "new-rust", "new-go", 1),
		strings.Replace(second, "dst:", "src:", 1),
		strings.Replace(second, `"qa"`, `"prod"`, 1),
		strings.Replace(second, `"version"`, `"final_tag":"dst:v0.0.2-rust","version"`, 1),
	} {
		if checkJournal(first+bad, images) == nil {
			t.Errorf("accepted wrong stage rollback state: %s", bad)
		}
	}
}

func TestGitLabPromotionInterruption(t *testing.T) {
	jobs := []handoffJob{
		{ID: 11, Name: promotionJob, Status: "running"},
		{ID: 12, Name: "Publish: release", Status: "created"},
		{ID: 13, Name: "Publish: tidy up", Status: "created"},
	}
	if job, err := promotionAttempt(jobs, "created"); err != nil || job.ID != 11 {
		t.Fatal("expected a unique active promotion with blocked dependants")
	}
	if _, err := promotionAttempt(append(jobs, handoffJob{ID: 14, Name: promotionJob, Status: gitlabFailed}), "created"); err == nil {
		t.Fatal("accepted a previous promotion attempt")
	}
	jobs[1].Runner.ID = 42
	if _, err := promotionAttempt(jobs, "created"); err == nil {
		t.Fatal("accepted a dispatched publisher")
	}
}

func TestGitLabCheckpoint(t *testing.T) {
	const marker = "PROMOTION_WRITTEN:abc:11:END"
	const frame = "2026-11-04T08:48:02.284379Z 01O"
	for _, tc := range []struct {
		trace string
		want  bool
	}{
		{"prior\n" + marker + "\n", true},
		{frame + " \x1b[32m" + marker + "\x1b[0m\r\n", true},
		{frame + "+" + marker + "\n", true},
		{frame + "+" + marker, false},
		{frame + " $ echo " + marker + "\n", false},
		{"waiting\r" + marker + "\n", false},
		{marker + " suffix\n", false},
		{"PROMOTION_WRITTEN:abc:111:END\n", false},
		{"PROMOTION_WRITTEN:def:11:END\n", false},
	} {
		if gitlabCheckpoint(tc.trace, marker) != tc.want {
			t.Errorf("unexpected checkpoint verdict for %q", tc.trace)
		}
	}
}

func TestGitLabRetryHistory(t *testing.T) {
	original := handoffJob{ID: 11, Name: promotionJob, Status: gitlabCanceled}
	jobs := []handoffJob{
		{ID: 12, Name: promotionJob, Status: conclusionSuccess},
		{ID: 21, Name: "Publish: release", Status: conclusionSuccess},
		{ID: 22, Name: "Publish: tidy up", Status: conclusionSuccess},
	}
	for _, tc := range []struct {
		name string
		old  []handoffJob
		want bool
	}{
		{"original", []handoffJob{original}, true},
		{"missing", nil, false},
		{"duplicate", []handoffJob{original, original}, false},
		{"extra retry", []handoffJob{original, {ID: 13, Name: promotionJob, Status: gitlabFailed}}, false},
		{"wrong outcome", []handoffJob{{ID: 11, Name: promotionJob, Status: gitlabFailed}}, false},
	} {
		if err := verifyPromotionRetry(append(jobs, tc.old...), 11, 12, gitlabCanceled); (err == nil) != tc.want {
			t.Errorf("%s: unexpected history verdict: %v", tc.name, err)
		}
	}
}

func TestGitLabRetryPromotion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changed bool
		id      int
	}{
		{"converges", false, 12}, {"journal replaced", true, 12}, {"other retry", false, 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			const project = "/projects/2"
			const pipeline = project + "/pipelines/7"
			var retried atomic.Bool
			mux.HandleFunc("GET "+pipeline+"/jobs", func(w http.ResponseWriter, req *http.Request) {
				id, status, next := 11, "failed", "skipped"
				original := ""
				if retried.Load() {
					id, status, next = tc.id, "success", "success"
					if req.URL.Query().Get("include_retried") == "true" {
						original = `{"id":11,"name":"Promote: images","status":"failed"},`
					}
				}
				_, _ = fmt.Fprintf(w, `[%s{"id":%d,"name":"Promote: images","status":"%s"},{"id":21,"name":"Publish: release","status":"%s"},{"id":22,"name":"Publish: tidy up","status":"%s"}]`, original, id, status, next, next)
			})
			mux.HandleFunc("GET "+project+"/jobs/11/artifacts/_release-promote/image-promotions.jsonl", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"version":2,"source_ref":"app@digest","final_tag":"app:v0.0.1","final_existed":%t}`, tc.changed && retried.Load())
			})
			mux.HandleFunc("PUT "+project+"/variables/FIXTURE_FAIL_AFTER_PROMOTION", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("POST "+project+"/jobs/11/retry", func(w http.ResponseWriter, _ *http.Request) {
				retried.Store(true)
				_, _ = fmt.Fprint(w, `{"id":12,"name":"Promote: images"}`)
			})
			mux.HandleFunc("GET "+project+"/jobs/12", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"id":12,"name":"Promote: images","status":"success"}`)
			})
			mux.HandleFunc("GET "+pipeline, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"id":7,"sha":"abc","source":"push","ref":"main","status":"success"}`)
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			journal, err := d.RetryPromotion(t.Context(), Repo{ID: 2}, RunResult{ID: "7", HeadSHA: "abc", Status: gitlabFailed}, []Promotion{{Ref: "app@digest", Final: "app:v0.0.1"}})
			if err == nil && journal != `{"version":2,"source_ref":"app@digest","final_tag":"app:v0.0.1","final_existed":false}` {
				t.Fatal("lost original rollback journal")
			}
			if !retried.Load() || (err == nil) != (tc.id == 12 && !tc.changed) {
				t.Fatalf("unexpected retry outcome: %v", err)
			}
		})
	}
}

func TestForgejoHandoffAttempts(t *testing.T) {
	labels := []string{"ordinary"}
	jobs := []forgeJob{
		{Name: "produce", ID: 1, Run: 7, Attempt: 1, Task: new(int64(11)), Status: conclusionSuccess, Labels: labels},
		{Name: "hold", ID: 2, Run: 7, Attempt: 1, Task: new(int64(12)), Status: forgejoCancelled, Labels: labels},
		{Name: "verify", ID: 3, Run: 7, Attempt: 1, Task: new(int64), Status: forgejoCancelled, Labels: labels},
	}
	before, err := handoffJobs(jobs, "7")
	if err != nil || !before.held(forgejoCancelled, labels) {
		t.Fatal("expected cancelled hold and withheld consumer")
	}
	after := before
	after.hold.Attempt, after.hold.Task, after.hold.Status = 2, new(int64(13)), conclusionSuccess
	after.consumer.Task, after.consumer.Status = new(int64(14)), conclusionSuccess
	if !after.resumed(before, labels) {
		t.Fatal("expected rerun with original producer")
	}
	after.producer.Task = new(int64(15))
	if after.resumed(before, labels) {
		t.Fatal("accepted a replacement producer task")
	}
	jobs[2].Run = 8
	if _, err := handoffJobs(jobs, "7"); err == nil {
		t.Fatal("accepted consumer from another run")
	}
}

func TestForgejoDispatchIdentity(t *testing.T) {
	trigger := Trigger{Kind: "workflow_dispatch", HeadSHA: "main-sha", Workflow: "development.yml"}
	for _, tc := range []struct {
		event, origin string
		want          bool
	}{
		{"", "workflow_dispatch", true},
		{"workflow_dispatch", "workflow_dispatch", true},
		{"push", "workflow_dispatch", false},
		{"workflow_dispatch", "", false},
		{"", "push", false},
	} {
		run := workflowRun{CommitSHA: trigger.HeadSHA, Workflow: trigger.Workflow, Event: tc.event, TriggerEvent: tc.origin}
		if run.matches(trigger) != tc.want {
			t.Errorf("event %q trigger_event %q: want match=%v", tc.event, tc.origin, tc.want)
		}
	}
	run := workflowRun{CommitSHA: trigger.HeadSHA, Workflow: trigger.Workflow, TriggerEvent: "push"}
	trigger.Kind = TriggerPush
	if run.matches(trigger) {
		t.Fatal("omitted event accepted for a push")
	}
}

func TestForgejoEarlyCheckpointFailure(t *testing.T) {
	mux := http.NewServeMux()
	const path = "/repos/org/app/actions"
	mux.HandleFunc("GET "+path+"/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[{"id":7,"commit_sha":"abc","workflow_id":"release.yml","event":"push","trigger_event":"push","status":"failure"}]}`)
	})
	mux.HandleFunc("GET "+path+"/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"id":2,"name":"Prepare: changelog","status":"failure","attempt":1,"task_id":22}]`)
	})
	mux.HandleFunc("GET "+path+"/jobs/2/logs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "private-url: HTTP 404")
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	trigger := Trigger{Kind: TriggerTag, HeadSHA: "abc", Workflow: "release.yml"}
	_, err := d.WaitReleaseCheckpoint(t.Context(), Repo{Owner: "org", Name: "app"}, trigger, nil, AfterBuild)
	if !errors.Is(err, ErrVerification) || !strings.Contains(err.Error(), "Prepare: changelog (failure), HTTP 404") ||
		strings.Contains(err.Error(), "private-url") {
		t.Fatal("expected only allowlisted diagnostics for the failed checkpoint")
	}
}

func TestForgejoRunIdentityAndRefusal(t *testing.T) {
	mux := http.NewServeMux()
	const path = "/repos/org/app/actions"
	const matching = `{"id":7,"commit_sha":"abc","workflow_id":"release.yml","event":"push","trigger_event":"push","status":"failure"}`
	mux.HandleFunc("GET "+path+"/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[
			{"id":9,"commit_sha":"abc","workflow_id":"other.yml","event":"push","trigger_event":"push","status":"success"},
			{"id":8,"commit_sha":"abc","workflow_id":"release.yml","event":"push","trigger_event":"schedule","status":"success"},
			{"id":6,"commit_sha":"old","workflow_id":"release.yml","event":"push","trigger_event":"push","status":"success"},`+matching+`]}`)
	})
	mux.HandleFunc("GET "+path+"/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"id":1,"status":"success","attempt":1},{"id":2,"name":"prepare","status":"failure","attempt":2}]`)
	})
	mux.HandleFunc("GET "+path+"/jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "2" || r.URL.Query().Get("attempt") != "2" {
			t.Error("read logs from the wrong job or attempt")
		}
		_, _ = fmt.Fprint(w, "signature rejected\nsyft oci-dir:/private/path")
	})
	mux.HandleFunc("GET /ambiguous", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[`+matching+`,`+matching+`]}`)
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	trigger := Trigger{Kind: TriggerTag, HeadSHA: "abc", Workflow: "release.yml"}
	result, err := d.WaitForRun(t.Context(), Repo{Owner: "org", Name: "app"}, trigger)
	if err != nil || result.ID != "7" || !result.RejectedFor("signature rejected") {
		t.Fatalf("wrong result: %+v, %v", result, err)
	}
	if result.FailureMarkers() != "job 2 known trace markers: syft oci-dir:, syft" {
		t.Fatal("expected only the failed job ID and allowlisted diagnostics")
	}
	result.Repo, result.HeadSHA = Repo{Owner: "org", Name: "app"}, trigger.HeadSHA
	if err = d.VerifyOnlyRun(t.Context(), result); !errors.Is(err, ErrVerification) {
		t.Fatalf("expected additional runs to invalidate a single-run trial: %v", err)
	}
	if _, _, err := d.pollLatestRun(t.Context(), d.endpoint.APIBaseURL+"/ambiguous", trigger); !errors.Is(err, ErrVerification) {
		t.Fatalf("ambiguous run: %v", err)
	}
}

func TestGitLabFailureBehindSkippedJobs(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "failed" {
			_, _ = fmt.Fprint(w, `[{"id":30,"name":"downstream","status":"skipped"}]`)

			return
		}
		_, _ = fmt.Fprint(w, `[{"id":9,"name":"Runtime build amd64: [base]","status":"failed"},{"id":8,"name":"private job","status":"failed"}]`)
	})
	mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "Runtime build: stage engine\nprivate trace data")
	})
	mux.HandleFunc("GET /projects/42/jobs/8/trace", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "Runtime build: write receipt\n413 Request Entity Too Large private-url")
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	run := RunResult{ID: "7"}
	d.addFailureDetails(t.Context(), Repo{ID: 42}, Trigger{}, &run)
	if run.FailureMarkers() != "job 9 known trace markers: --- job Runtime build, Runtime build: stage engine\njob 8 known trace markers: Runtime build: write receipt, 413 Request Entity Too Large" {
		t.Fatal("expected only the failed runtime job and stage markers")
	}
}

func TestGitLabStandaloneJobLog(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"id":9,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"name":"publish","status":"success","runner":{"id":12},"tag_list":[]}]`)
	})
	mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "digest  pom.xml")
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
	if trace, err := d.SingleJobLog(t.Context(), run, "publish"); err != nil || trace != "digest  pom.xml" {
		t.Fatalf("standalone job trace: %v", err)
	}
	if _, err := d.SingleJobLog(t.Context(), run, "publish", "privileged"); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted the wrong runner route")
	}
	if err := d.VerifyJobMarker(t.Context(), run, "publish", "digest", nil); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a standalone job as a check component")
	}
}

func TestGitLabCheckMarker(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include_retried") != "true" {
			t.Error("job inventory hides retried attempts")
		}
		_, _ = fmt.Fprint(w, `[
			{"id":8,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"name":"Restricted job profile","status":"success","runner":{"id":12},"tag_list":[]},
			{"id":9,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"},"name":"keyless","status":"success","runner":{"id":12},"tag_list":[]}]`)
	})
	mux.HandleFunc("GET /projects/42/jobs/9/trace", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "KEYLESS_VERIFIED:abc")
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	run := RunResult{ID: "7", Repo: Repo{ID: 42}, HeadSHA: "abc"}
	if _, err := d.SingleJobLog(t.Context(), run, "keyless"); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a check component as a standalone job")
	}
	if err := d.VerifyJobMarker(t.Context(), run, "keyless", "KEYLESS_VERIFIED:abc", nil); err != nil {
		t.Fatal(err)
	}
	if err := d.VerifyJobMarker(t.Context(), run, "keyless", "KEYLESS_VERIFIED:def", nil); !errors.Is(err, ErrVerification) {
		t.Fatalf("wrong revision: %v", err)
	}
	run.HeadSHA = "def"
	if err := d.VerifyJobMarker(t.Context(), run, "keyless", "KEYLESS_VERIFIED:abc", nil); !errors.Is(err, ErrVerification) {
		t.Fatalf("accepted a marker from another commit: %v", err)
	}
}

func TestGitLabPipelineAndTrace(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/42/pipelines", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("sha") != "abc" || q.Get("ref") != "release-request/v1" || q.Get("source") != "push" {
			t.Errorf("unbound pipeline: %v", q)
		}
		_, _ = fmt.Fprint(w, `[{"id":7,"status":"failed","sha":"abc","ref":"release-request/v1","source":"push"}]`)
	})
	mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"id":1,"status":"skipped"},{"id":2,"status":"failed","name":"verify"}]`)
	})
	mux.HandleFunc("GET /projects/42/jobs/{id}/trace", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "2" {
			t.Error("non-failed job used for rejection evidence")
		}
		_, _ = fmt.Fprint(w, strings.Repeat(".", 9000)+"bad provenance")
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	result, err := d.WaitForRun(t.Context(), Repo{ID: 42}, Trigger{Kind: TriggerTag, HeadSHA: "abc", Tag: "release-request/v1"})
	if err != nil || !result.RejectedFor("bad provenance") {
		t.Fatalf("missing trace, err: %v", err)
	}
}

func TestGitLabPolicyReadback(t *testing.T) {
	sha := strings.Repeat("a", 40)
	coordinate := "policy.yml@lab/control:" + sha
	for _, retained := range []bool{false, true} {
		mux := http.NewServeMux()
		mux.HandleFunc("PUT /projects/42", func(w http.ResponseWriter, r *http.Request) {
			var settings map[string]any
			if err := json.NewDecoder(r.Body).Decode(&settings); err != nil || settings["ci_config_path"] != coordinate ||
				settings["ci_pipeline_variables_minimum_override_role"] != "no_one_allowed" || settings["ci_push_repository_for_job_token_allowed"] != false {
				t.Error("policy restrictions missing")
			}
			w.WriteHeader(http.StatusOK)
		})
		mux.HandleFunc("GET /projects/42", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"ci_config_path":%q,"ci_pipeline_variables_minimum_override_role":"no_one_allowed","ci_push_repository_for_job_token_allowed":%t}`, coordinate, !retained)
		})
		mux.HandleFunc("POST /projects/42/protected_tags", func(w http.ResponseWriter, _ *http.Request) {
			if !retained {
				t.Error("protected a tag despite policy drift")
			}
			w.WriteHeader(http.StatusCreated)
		})
		driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		repo := Repo{ID: 42}
		control := Repo{Owner: "lab", Name: "control", ID: 43}
		if err := driver.PinReleasePolicy(t.Context(), repo, repo, sha); !errors.Is(err, ErrVerification) {
			t.Fatal("accepted consumer as policy")
		}
		if err := driver.PinReleasePolicy(t.Context(), repo, control, strings.Repeat("z", 40)); !errors.Is(err, ErrVerification) {
			t.Fatal("accepted invalid commit")
		}
		err := driver.PinReleasePolicy(t.Context(), repo, control, sha)
		if (err == nil) != retained {
			t.Fatalf("retained=%v: %v", retained, err)
		}
	}
}

func TestGitLabPolicyJobSet(t *testing.T) {
	const build = `{"name":"build-from-policy","status":"success"}`
	const sign = `{"name":"sign-from-policy","status":"success"}`
	for _, tc := range []struct {
		jobs string
		ok   bool
	}{
		{build + "," + sign, true},
		{build, false},
		{build + "," + build, false},
		{build + "," + sign + `,{"name":"extra","status":"success"}`, false},
		{build + `,{"name":"sign-from-policy","status":"skipped"}`, false},
		{build + `,{"name":"sign-from-policy","status":"success","allow_failure":true}`, false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /projects/42/pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, "["+tc.jobs+"]")
		})
		driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
		if err := driver.VerifyPolicyJobs(t.Context(), Repo{ID: 42}, "7"); (err == nil) != tc.ok {
			t.Fatalf("jobs %s: %v", tc.jobs, err)
		}
	}
}

func TestVariableErrorsDoNotEchoValues(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "inert-marker", http.StatusBadRequest) })
	for _, driver := range []ForgeDriver{&ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}, &GitLabDriver{localAPI(t, labcontract.GitLab, mux)}} {
		err := driver.ConfigureAuth(t.Context(), Repo{ID: 42, Name: "app", Owner: "lab"}, nil, map[string]string{"TEST": "inert-marker"})
		if !errors.Is(err, ErrHTTPStatus) || strings.Contains(err.Error(), "inert-marker") {
			t.Errorf("unexpected variable error: %v", err)
		}
	}
}

func TestReleaseLookupEvidence(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/org/app/releases/tags/v1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"tag_name":"v1","assets":[{"name":"app","browser_download_url":"https://example.invalid/app","size":3}]}`)
	})
	mux.HandleFunc("GET /projects/42/releases/v1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"tag_name":"v1","assets":{"links":[{"name":"app","url":"https://example.invalid/app"}]}}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/forbidden") {
			http.Error(w, "forbidden", http.StatusForbidden)

			return
		}
		http.NotFound(w, r)
	})
	repo := Repo{ID: 42, Owner: "org", Name: "app"}
	for _, driver := range []ForgeDriver{&ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}, &GitLabDriver{localAPI(t, labcontract.GitLab, mux)}} {
		t.Run(driver.Name(), func(t *testing.T) {
			rel, err := driver.FetchRelease(t.Context(), repo, "v1")
			if err != nil || rel.TagName != "v1" || len(rel.Assets) != 1 || rel.Assets[0].DownloadURL != "https://example.invalid/app" {
				t.Fatalf("bad release: %+v, %v", rel, err)
			}
			if _, err := driver.FetchRelease(t.Context(), repo, "missing"); !errors.Is(err, ErrReleaseNotFound) {
				t.Fatalf("missing release: %v", err)
			}
			if _, err := driver.FetchRelease(t.Context(), repo, "forbidden"); !errors.Is(err, ErrHTTPStatus) || errors.Is(err, ErrReleaseNotFound) {
				t.Fatalf("authorization failure treated as absence: %v", err)
			}
		})
	}
}

func TestSelfBuildIndex(t *testing.T) {
	const path = ".github/workflows/self-pullrequest.yml"
	index := &github.Workflows{Workflows: []*github.Workflow{
		{Path: new(".github/workflows/unrelated.yml"), State: new("active")},
	}}
	if ready, err := selfBuildIndexed(index, path, true); ready || err != nil {
		t.Fatal("an unrelated workflow must leave discovery pending")
	}
	if _, err := selfBuildIndexed(index, path, false); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a missing gate after discovery")
	}
	gate := &github.Workflow{Path: new(path), State: new("disabled_manually")}
	index.Workflows = append(index.Workflows, gate)
	if _, err := selfBuildIndexed(index, path, true); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted an inactive gate")
	}
	gate.State = new("active")
	if ready, err := selfBuildIndexed(index, path, false); !ready || err != nil {
		t.Fatalf("active gate: %v", err)
	}
}

func TestGitHubSelfBuildFailure(t *testing.T) {
	job := &github.WorkflowJob{Conclusion: new("failure")}
	if got := githubSelfBuildFailure(job); got != "no failed step reported (0 steps)" {
		t.Fatalf("missing steps: %q", got)
	}
	job.Steps = []*github.TaskStep{
		{Name: new("Set up Go"), Conclusion: new("success")},
		{Name: new("Build this checkout"), Conclusion: new("skipped")},
		{Number: new(int64(6)), Name: new("Run unit tests"), Conclusion: new("failure")},
	}
	if got := githubSelfBuildFailure(job); got != "step 6: Run unit tests" {
		t.Fatalf("failed phase: %q", got)
	}
	job.Steps[2].Name = new("Run unit tests\nprivate fixture")
	if got := githubSelfBuildFailure(job); got != "step 6" {
		t.Fatalf("unexpected step label: %q", got)
	}
	job.Conclusion = new("success")
	if got := githubSelfBuildFailure(job); got != "" {
		t.Fatalf("successful job: %q", got)
	}
}

func TestGitHubRunIdentity(t *testing.T) {
	trigger := Trigger{Workflow: "pr.yml", Kind: TriggerPR, Branch: "feature", HeadSHA: strings.Repeat("a", 40)}
	id, path, event, status := int64(7), ".github/workflows/pr.yml", "pull_request", "completed"
	attempt := 1
	run := &github.WorkflowRun{ID: &id, Path: &path, Event: &event, Status: &status, HeadSHA: &trigger.HeadSHA, RunAttempt: &attempt}
	run.Repository = &github.Repository{ID: new(int64(42))}
	run.HeadBranch = new("feature")
	if got, err := completedGitHubRun([]*github.WorkflowRun{run}, 42, trigger); err != nil || got.ID != "7" {
		t.Fatal("expected the matching completed run")
	}
	if _, err := completedGitHubRun([]*github.WorkflowRun{run}, 43, trigger); err == nil {
		t.Fatal("accepted a different repository")
	}
	if _, err := completedGitHubRun([]*github.WorkflowRun{run, run}, 42, trigger); err == nil {
		t.Fatal("accepted ambiguous runs")
	}
	for _, other := range []Trigger{
		{Workflow: trigger.Workflow, Kind: TriggerPR, Branch: "other", HeadSHA: trigger.HeadSHA},
		{Workflow: "push.yml", Kind: TriggerPR, Branch: "feature", HeadSHA: trigger.HeadSHA},
		{Workflow: trigger.Workflow, Kind: TriggerPush, BaseBranch: "feature", HeadSHA: trigger.HeadSHA},
		{Workflow: trigger.Workflow, Kind: TriggerPR, Branch: "feature", HeadSHA: strings.Repeat("b", 40)},
	} {
		if _, err := completedGitHubRun([]*github.WorkflowRun{run}, 42, other); err == nil {
			t.Errorf("accepted unrelated run for %+v", other)
		}
	}
	attempt = 2
	if _, err := completedGitHubRun([]*github.WorkflowRun{run}, 42, trigger); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a rerun of the matching workflow")
	}
}

func TestGitHubDraftCheckpoint(t *testing.T) {
	run := &github.WorkflowRun{ID: new(int64(7)), HeadBranch: new("v1.0.0"), Status: new("in_progress"),
		Repository: &github.Repository{ID: new(int64(42))}}
	asset := &github.ReleaseAsset{Name: new("payload.txt"), State: new("uploaded")}
	draft := &github.RepositoryRelease{ID: 11, Draft: true, TagName: "v1.0.0",
		Name: new("checkpoint-7-1"), Assets: []*github.ReleaseAsset{asset}}
	valid := func() bool { return draftCheckpoint(run, draft, 42, "v1.0.0") }
	if valid() {
		t.Fatal("accepted upload without an asset ID")
	}
	asset.ID = new(int64(17))
	if !valid() || draftCheckpoint(run, draft, 43, "v1.0.0") {
		t.Fatal("wrong draft repository decision")
	}
	draft.Name = new("checkpoint-7-2")
	if valid() {
		t.Fatal("accepted draft from retry")
	}
	draft.Name = new("checkpoint-7-1")
	asset.State = new("starter")
	if valid() {
		t.Fatal("accepted unfinished upload")
	}
	job := &github.WorkflowJob{ID: new(int64(13)), RunID: run.ID, RunAttempt: new(int64(1)), HeadSHA: new("abc"),
		Name: new("draft"), Status: new("completed"), Conclusion: new("cancelled")}
	prepare := *job
	prepare.ID, prepare.Name, prepare.Conclusion = new(int64(12)), new("prepare"), new("success")
	jobs := &github.Jobs{TotalCount: new(2), Jobs: []*github.WorkflowJob{job, &prepare}}
	matches := func(id int64, head string, retried bool) bool {
		_, err := draftJobs(jobs, id, head, retried)

		return err == nil
	}
	if !matches(7, "abc", false) || matches(7, "other", false) || matches(8, "abc", false) {
		t.Fatal("wrong cancelled job identity decision")
	}
	retry := *job
	retry.Steps = []*github.TaskStep{{Name: new("Verify surviving draft"), Conclusion: new("success")}}
	retry.ID, retry.RunAttempt, retry.Conclusion = new(int64(14)), new(int64(2)), new("success")
	retained := prepare
	retained.ID, retained.RunAttempt = new(int64(15)), new(int64(2))
	jobs = &github.Jobs{TotalCount: new(4), Jobs: []*github.WorkflowJob{job, &prepare, &retained, &retry}}
	if !matches(7, "abc", true) || matches(7, "abc", false) {
		t.Fatal("wrong retry history decision")
	}
	retry.Steps[0].Conclusion = new("skipped")
	if matches(7, "abc", true) {
		t.Fatal("accepted a skipped draft comparison")
	}
	retry.Steps[0].Conclusion = new("success")
	retry.ID = job.ID
	if matches(7, "abc", true) {
		t.Fatal("accepted reused job ID")
	}
	retry.ID = new(int64(14))
	job.RunAttempt = new(int64(2))
	if matches(7, "abc", true) {
		t.Fatal("accepted a cancelled retry")
	}
}

func TestGitHubDraftCheckpoint_Continuity(t *testing.T) {
	checkpoint := DraftCheckpoint{Run: 7, Draft: 11, Asset: 17, Tag: "v1.0.0", TagObject: "original"}
	for _, tc := range []struct {
		name         string
		draft, asset int64
		tag          string
		want         error
	}{
		{"unchanged", 11, 17, "original", nil},
		{"replaced draft", 12, 17, "original", ErrVerification},
		{"reuploaded payload", 11, 18, "original", ErrVerification},
		{"rewritten annotation", 11, 17, "replacement", ErrVerification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releases := []*github.RepositoryRelease{{
				ID: tc.draft, Draft: true, TagName: "v1.0.0", Name: new("checkpoint-7-1"),
				Assets: []*github.ReleaseAsset{{ID: &tc.asset, Name: new("payload.txt"), State: new("uploaded")}},
			}}
			if err := checkpoint.Verify(releases, tc.tag); !errors.Is(err, tc.want) {
				t.Fatalf("checkpoint verification: got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGitHubDraftCheckpoint_Metadata(t *testing.T) {
	checkpoint := DraftCheckpoint{Run: 7, Draft: 11, Asset: 17, Tag: "v1.0.0", TagObject: "original"}
	for name, change := range map[string]func(*github.RepositoryRelease){
		"retagged":    func(r *github.RepositoryRelease) { r.TagName = "v1.0.1" },
		"other run":   func(r *github.RepositoryRelease) { r.Name = new("checkpoint-8-1") },
		"prerelease":  func(r *github.RepositoryRelease) { r.Prerelease = true },
		"published":   func(r *github.RepositoryRelease) { r.Draft = false },
		"timestamped": func(r *github.RepositoryRelease) { r.PublishedAt = &github.Timestamp{} },
	} {
		draft := &github.RepositoryRelease{ID: 11, Draft: true, TagName: checkpoint.Tag, Name: new("checkpoint-7-1"),
			Assets: []*github.ReleaseAsset{{ID: new(int64(17)), Name: new("payload.txt"), State: new("uploaded")}}}
		change(draft)
		if checkpoint.Verify([]*github.RepositoryRelease{draft}, checkpoint.TagObject) == nil {
			t.Errorf("accepted %s draft", name)
		}
	}
}

func TestGitHubDraftHistory(t *testing.T) {
	trigger := Trigger{Kind: TriggerTag, Tag: "v1.0.0", Workflow: "draft.yml", HeadSHA: "head"}
	run := &github.WorkflowRun{ID: new(int64(7)), RunAttempt: new(2), Repository: &github.Repository{ID: new(int64(42))},
		HeadBranch: &trigger.Tag, HeadSHA: &trigger.HeadSHA, Path: new(".github/workflows/draft.yml"), Event: new("push"),
		Status: new("completed"), Conclusion: new("success")}
	valid := func(runs ...*github.WorkflowRun) bool { return onlyDraftRetry(runs, Repo{ID: 42}, trigger, 7) }
	other := *run
	other.ID = new(int64(8))
	if !valid(run) || valid(&other) || valid(run, &other) {
		t.Fatal("expected exactly the checkpoint run")
	}
	run.RunAttempt = new(1)
	if valid(run) {
		t.Fatal("accepted the first attempt as recovery")
	}
}

func TestGitHubProcessedAnalysis(t *testing.T) {
	ref, stale, id := "refs/pull/3/merge", "old-merge", "processed"
	if processedAnalysis(&github.ScanningAnalysis{Ref: &ref, CommitSHA: &stale, SarifID: &id}, ref, "merge") {
		t.Fatal("accepted a processed analysis for a previous revision of the same PR")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") != "refs/pull/3/merge" || r.URL.Path != "/repos/org/app/code-scanning/analyses" {
			t.Error("analysis request not scoped to the scratch PR")
		}
		_, _ = fmt.Fprint(w, `[{"ref":"refs/pull/3/merge","commit_sha":"merge","sarif_id":"processed","error":""}]`)
	}))
	defer server.Close()
	base := server.URL + "/"
	client, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(&base, &base))
	if err != nil {
		t.Fatal(err)
	}
	if err := waitForAnalysis(t.Context(), client.CodeScanning, Repo{Owner: "org", Name: "app"}, "refs/pull/3/merge", "merge"); err != nil {
		t.Fatal(err)
	}
}

func TestSignedSubjectDelivery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = fmt.Fprint(w, map[string]string{"/binary": "binary", "/change": "change", "/short": "short"}[r.URL.Path])
	}))
	defer server.Close()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("binary")))
	sum := hash + "  app\n"
	stmt := `{"_type":"https://in-toto.io/Statement/v1","predicateType":"https://slsa.dev/provenance/v1","subject":[{"name":"app","digest":{"sha256":"` + hash + `"}}]}`
	for _, tc := range []struct {
		name, body, sums, statement string
		ok                          bool
	}{
		{"verified", "binary", sum, stmt, true},
		{"tampered", "change", sum, stmt, false},
		{"truncated", "short", sum, stmt, false},
		{"missing", "", sum, stmt, false},
		{"duplicate", "binary", sum + sum, stmt, false},
		{"wrong subject", "binary", sum, strings.ReplaceAll(stmt, `"app"`, `"another"`), false},
		{"wrong digest", "binary", sum, strings.ReplaceAll(stmt, hash, strings.Repeat("0", 64)), false},
		{"wrong type", "binary", sum, strings.ReplaceAll(stmt, "provenance/v1", "other/v1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rel Release
			if tc.body != "" {
				rel.Assets = []ReleaseAsset{{Name: "app", Size: 6, DownloadURL: server.URL + "/" + tc.body}}
			}
			err := VerifySubjects(t.Context(), server.Client(), rel, []byte(tc.sums), []byte(tc.statement), t.TempDir(), func(s string) bool { return s == "app" })
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
