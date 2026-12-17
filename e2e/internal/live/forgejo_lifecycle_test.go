// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labclient/labclienttest"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoLinkedReleaseKeys(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			checkLinkedReleaseKeys(t, format)
		})
	}
}

type linkedForge struct {
	mu        sync.Mutex
	writes    []string
	responses map[string]string
}

func (f *linkedForge) checkFileSnapshotRuns(t *testing.T, d *ForgejoDriver, review, snapshot RunResult, runs string) {
	t.Helper()
	opened := *review.Repo.openedPR
	opened.Head.Ref = "development"
	review.Repo.openedPR = &opened
	review.Repo.ObjectFormat = ""
	snapshot.Repo = review.Repo
	for _, tc := range []struct {
		name, inventory string
		want            error
	}{
		{"main push", runs, nil},
		{"same SHA development push", strings.Replace(runs, "refs/heads/main", "refs/heads/development", 1), ErrVerification},
		{"different review", strings.Replace(runs, `"id":1`, `"id":3`, 1), ErrVerification},
		{"extra run", strings.Replace(runs, "[", `[{"id":3},`, 1), ErrVerification},
	} {
		f.mu.Lock()
		f.responses = map[string]string{"/actions/runs": tc.inventory}
		f.mu.Unlock()
		if err := d.VerifyMergeSnapshotRuns(t.Context(), review, snapshot, "development"); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

func (f *linkedForge) newRepo(t *testing.T, opts RepoOpts) (*ForgejoDriver, Repo) {
	t.Helper()
	var owner, name string
	server := labclienttest.NewServer(t, labcontract.Forgejo, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/user/repos") {
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			name = body.Name
			f.responses = map[string]string{"": fmt.Sprintf(`{"id":21,"full_name":%q,"private":%t}`, owner+"/"+name, opts.Private)}
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"id":21,"name":%q,"owner":{"login":%q},"full_name":%q,"private":%t}`, name, owner, owner+"/"+name, opts.Private)

			return
		}
		_, path, ok := strings.Cut(r.URL.Path, "/repos/"+owner+"/"+name)
		if !ok {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)

			return
		}
		if r.Method != http.MethodGet {
			f.writes = append(f.writes, r.Method+" "+path)
			w.WriteHeader(http.StatusNoContent)

			return
		}
		_, _ = fmt.Fprint(w, f.responses[path])
	}))
	session, err := labclient.OpenSession(labclient.SessionOptions{
		Account: "fixture", ContractFile: server.ContractFile, Namespace: DefaultNamespace,
		ClientOptions: []labclient.Option{labclient.WithHTTPClient(server.HTTPClient())},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	owner = server.Endpoint.Owner()
	driver, err := NewLabDriver(session, session.Endpoints()[0])
	if err != nil {
		t.Fatal(err)
	}
	d, ok := driver.(*ForgejoDriver)
	if !ok {
		t.Fatal("expected Forgejo driver")
	}
	repo, err := d.CreateScratchRepo(t.Context(), "lifecycle", opts)
	if err != nil {
		t.Fatal(err)
	}

	return d, repo
}

func checkLinkedReleaseKeys(t *testing.T, format string) {
	t.Helper()
	private := format == "sha256"
	width := 40
	if private {
		width = 64
	}
	base, head, merge := strings.Repeat("a", width), strings.Repeat("b", width), strings.Repeat("c", width)
	var f linkedForge
	d, repo := f.newRepo(t, RepoOpts{Private: private, ObjectFormat: format})
	repo.openedPR = &pull{Number: 7, State: "open", Merged: new(bool)}
	repo.openedPR.Base.Ref, repo.openedPR.Base.SHA = "main", base
	repo.openedPR.Head.Ref, repo.openedPR.Head.SHA = "snapshot-check", head
	review := RunResult{ID: "1", Repo: repo, HeadSHA: head, Conclusion: "success"}
	snapshot := RunResult{ID: "2", Repo: repo, HeadSHA: merge, Conclusion: "success"}
	bot := &SSHSigner{PublicKeyLine: "fixture", PrivateKeyPEM: "fixture"}
	identity := fmt.Sprintf(`{"id":21,"full_name":%q,"private":%t,"empty":false}`, repo.Owner+"/"+repo.Name, private)
	pulls := fmt.Sprintf(`[{"number":7,"state":"closed","merged":true,"merge_commit_sha":%q,"head":{"ref":"snapshot-check","sha":%q},"base":{"ref":"main"}}]`, merge, head)
	branches := fmt.Sprintf(`[{"name":"main","commit":{"id":%q}},{"name":"snapshot-check","commit":{"id":%q}}]`, merge, head)
	prRun := fmt.Sprintf(`{"id":1,"workflow_id":"pullrequest.yml","commit_sha":%q,"event":"pull_request","trigger_event":"pull_request","status":"success"}`, head)
	payload := fmt.Sprintf(`{"ref":"refs/heads/main","before":%q,"after":%q}`, base, merge)
	event := fmt.Sprintf(`"event_payload":%q,`, payload)
	runs := fmt.Sprintf(`{"workflow_runs":[%s,{"id":2,"workflow_id":"snapshot.yml","commit_sha":%q,"prettyref":"main","is_ref_deleted":false,%s"event":"push","trigger_event":"push","status":"success"}]}`, prRun, merge, event)
	t.Run("reviewed file snapshot", func(t *testing.T) {
		f.checkFileSnapshotRuns(t, d, review, snapshot, runs)
	})
	t.Run("publisher after review", func(t *testing.T) {
		open := fmt.Sprintf(`{"number":7,"state":"open","merged":false,"head":{"ref":"snapshot-check","sha":%q},"base":{"ref":"main","sha":%q}}`, head, base)
		f.mu.Lock()
		f.responses = map[string]string{
			"": identity, "/pulls": "[" + open + "]", "/pulls/7": open,
			"/git/commits/" + head: fmt.Sprintf(`{"sha":%q,"parents":[{"sha":%q}]}`, head, base),
			"/branches":            strings.Replace(branches, merge, base, 1),
			"/actions/runs":        `{"workflow_runs":[` + prRun + `]}`,
			"/tags":                "[]", "/releases": "[]", "/keys": "[]", "/actions/secrets": "[]",
		}
		f.mu.Unlock()
		// Only the clean review may reach the contract's publisher loader.
		if err := d.ConfigureLinkedSnapshot(t.Context(), review, ""); !errors.Is(err, labcontract.ErrFile) {
			t.Fatalf("expected missing publisher receipt: %v", err)
		}
		for path, changed := range map[string]string{
			"/pulls/7": strings.Replace(open, head, merge, 1), "/actions/runs": `{"workflow_runs":[` + strings.Replace(prRun, "success", "failure", 1) + `]}`,
			"/keys": "[{}]", "/actions/secrets": "[{}]", "/branches": branches,
		} {
			f.mu.Lock()
			original := f.responses[path]
			f.responses[path] = changed
			f.mu.Unlock()
			if err := d.ConfigureLinkedSnapshot(t.Context(), review, ""); !errors.Is(err, ErrVerification) {
				t.Fatalf("expected refusal before loading publisher for changed %s: %v", path, err)
			}
			f.mu.Lock()
			f.responses[path] = original
			f.mu.Unlock()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.writes) != 0 {
			t.Fatalf("unexpected writes: %v", f.writes)
		}
	})
	for _, tc := range []struct{ name, path, body string }{
		{"ordinary setup", "", identity},
		{"recreated", "", strings.Replace(identity, "21", "22", 1)},
		{"renamed", "", strings.Replace(identity, repo.Name, "other", 1)},
		{"wrong format", "", strings.Replace(identity, "}", `,"object_format_name":"other"}`, 1)},
		{"visibility changed", "", fmt.Sprintf(`{"id":21,"full_name":%q,"private":%t}`, repo.Owner+"/"+repo.Name, !private)},
		{"different PR", "/pulls", strings.Replace(pulls, `"number":7`, `"number":8`, 1)},
		{"before merge", "/pulls", strings.Replace(pulls, "closed", "open", 1)},
		{"wrong merge", "/pulls", strings.Replace(pulls, merge, base, 1)},
		{"moved head", "/branches", strings.Replace(branches, head, base, 1)},
		{"missing snapshot", "/actions/runs", `{"workflow_runs":[]}`},
		{"extra run", "/actions/runs", strings.Replace(runs, "[", `[{"id":3},`, 1)},
		{"duplicate run", "/actions/runs", strings.Replace(runs, `"id":2`, `"id":1`, 1)},
		{"unrelated push", "/actions/runs", strings.Replace(runs, "snapshot.yml", "other.yml", 1)},
		{"wrong trigger", "/actions/runs", strings.Replace(runs, "push", "workflow_dispatch", 1)},
		{"same SHA other branch", "/actions/runs", strings.Replace(runs, "refs/heads/main", "refs/heads/other", 1)},
		{"same SHA same named tag", "/actions/runs", strings.Replace(runs, "refs/heads/main", "refs/tags/main", 1)},
		{"conflicting pretty ref", "/actions/runs", strings.Replace(runs, `"prettyref":"main"`, `"prettyref":"other"`, 1)},
		{"deleted ref", "/actions/runs", strings.Replace(runs, `"is_ref_deleted":false`, `"is_ref_deleted":true`, 1)},
		{"missing deletion state", "/actions/runs", strings.Replace(runs, `"is_ref_deleted":false,`, "", 1)},
		{"missing push payload", "/actions/runs", strings.Replace(runs, event, "", 1)},
		{"malformed push payload", "/actions/runs", strings.Replace(runs, event, `"event_payload":"{",`, 1)},
		{"wrong push commit", "/actions/runs", strings.Replace(runs, event, strings.Replace(event, merge, head, 1), 1)},
		{"failed snapshot", "/actions/runs", strings.ReplaceAll(runs, `"push","status":"success"`, `"push","status":"failure"`)},
		{"early request", "/tags", `[{}]`},
		{"early release", "/releases", `[{}]`},
		{"prior key", "/keys", `[{}]`},
		{"no publisher", "/actions/secrets", `[]`},
		{"extra authority", "/actions/secrets", `[{"name":"SNAPSHOT_REGISTRY_PASSWORD"},{"name":"RELEASE_TOKEN"}]`},
		{"verified snapshot", "", identity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mu.Lock()
			f.responses = map[string]string{
				"": identity, "/pulls": pulls, "/branches": branches, "/actions/runs": runs,
				"/tags": "[]", "/releases": "[]", "/keys": "[]", "/actions/secrets": fmt.Sprintf(`[{"name":%q}]`, snapshotPassword),
			}
			f.responses[tc.path] = tc.body
			f.writes = nil
			f.mu.Unlock()
			var err error
			if tc.name == "ordinary setup" {
				err = d.ProvisionReleaseKeys(t.Context(), repo, bot, "fixture", "fixture")
			} else {
				err = d.ProvisionLinkedReleaseKeys(t.Context(), review, snapshot, bot, "fixture", "fixture")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			writes := f.writes
			if tc.name != "verified snapshot" {
				if !errors.Is(err, ErrVerification) || len(writes) != 0 {
					t.Fatalf("want refusal without writes, got %v, %v", err, writes)
				}

				return
			}
			slices.Sort(writes)
			want := []string{"POST /keys", "PUT /actions/secrets/RELEASE_COSIGN_PASSPHRASE", "PUT /actions/secrets/RELEASE_COSIGN_PRIVATE_KEY", "PUT /actions/secrets/RELEASE_SSH_SIGNING_KEY"}
			if err != nil || !slices.Equal(writes, want) {
				t.Fatalf("unexpected provisioning: %v, %v", err, writes)
			}
		})
	}
}
