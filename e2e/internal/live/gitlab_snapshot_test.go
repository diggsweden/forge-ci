// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/fstest"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabSnapshotMetadataInventory(t *testing.T) {
	for _, tc := range []struct {
		name, extra  string
		missingChild bool
	}{
		{name: "complete"},
		{name: "missing child pipeline", missingChild: true},
		{name: "extra planner file", extra: "/plan"},
		{name: "extra collector file", extra: "/collect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archives := map[string]fstest.MapFS{
				"/plan": {
					"snapshot-plan.json": {Data: []byte("{}")},
					"snapshot-child.yml": {Data: []byte("jobs: {}")},
				},
				"/collect": {"container-images.json": {Data: []byte("[]")}},
			}
			if tc.missingChild {
				delete(archives["/plan"], "snapshot-child.yml")
			}
			if tc.extra != "" {
				archives[tc.extra]["unexpected.tgz"] = &fstest.MapFile{Data: []byte("package")}
			}
			mux := http.NewServeMux()
			for path, files := range archives {
				var buf bytes.Buffer
				writer := zip.NewWriter(&buf)
				if err := writer.AddFS(files); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write(buf.Bytes())
				})
			}
			driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			base := driver.endpoint.APIBaseURL
			plan, receipts, err := driver.snapshotMetadata(t.Context(), snapshotArchive{url: base + "/plan"}, snapshotArchive{url: base + "/collect"})
			if tc.missingChild || tc.extra != "" {
				if !errors.Is(err, ErrVerification) {
					t.Fatalf("expected inventory refusal, got %v", err)
				}

				return
			}
			if err != nil || string(plan) != "{}" || string(receipts) != "[]" {
				t.Fatalf("plan=%q receipts=%q err=%v", plan, receipts, err)
			}
		})
	}
}

func TestGitLabSnapshotWithoutPublisher(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/2/pipelines", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "[]")
	})
	mux.HandleFunc("GET /projects/2/protected_branches/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"name":"main","allow_force_push":false}`)
	})
	mux.HandleFunc("GET /projects/2/variables", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"key":"UNEXPECTED"}]`)
	})
	mux.HandleFunc("/", func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request before refusing project variables: %s %s", r.Method, r.URL.Path)
	})
	driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	if _, err := driver.RequestSnapshot(t.Context(), Repo{ID: 2}, "main-sha", "", ""); !errors.Is(err, ErrVerification) {
		t.Fatalf("file-only request must reject existing project variables: %v", err)
	}
}

func TestGitLabSnapshotFileArchive(t *testing.T) {
	const producer = "Snapshot: files workspace"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pipelines/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"name":"Snapshot: collect","id":11,"status":"success","runner":{"id":12},
			"tag_list":["ordinary"],"pipeline":{"id":7,"sha":"main"},"commit":{"id":"main"},
			"artifacts_file":{"filename":"artifacts.zip"}},
			{"name":"Snapshot: files workspace","id":9,"status":"success","runner":{"id":12},
			"tag_list":["ordinary"],"pipeline":{"id":7,"sha":"main"},"commit":{"id":"main"},
			"artifacts_file":{"filename":"workspace-0.0.0-snapshot-development-abcdef0.zip"}}]`)
	})
	driver := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	driver.endpoint.Runners = labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{"ordinary"}},
	}
	base := driver.endpoint.APIBaseURL
	jobs, err := driver.snapshotJobs(t.Context(), base, "7", "main", producer, "Snapshot: collect")
	if err != nil {
		t.Fatal(err)
	}
	if jobs[producer].url != base+"/jobs/9/artifacts" || jobs[producer].filename != "workspace-0.0.0-snapshot-development-abcdef0.zip" {
		t.Fatal("snapshot archive must come from the file job on the main pipeline")
	}
	driver.endpoint.Runners[0].Tags = []string{}
	if _, err = driver.snapshotJobs(t.Context(), base, "7", "main", producer, "Snapshot: collect"); !errors.Is(err, ErrVerification) {
		t.Fatalf("accepted jobs outside the ordinary pool: %v", err)
	}
}
