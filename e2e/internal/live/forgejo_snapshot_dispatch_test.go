// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoSnapshotDispatchOnSource(t *testing.T) {
	mux := http.NewServeMux()
	var requests atomic.Int32
	mux.HandleFunc("POST /repos/org/app/actions/workflows/test-snapshot-files.yml/dispatches", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["ref"] != "development" {
			t.Errorf("expected dispatch on development, got %v: %v", body, err)
		}
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /repos/org/app/actions/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"workflow_runs":[
			{"id":9,"commit_sha":"base","workflow_id":"test-snapshot-files.yml","trigger_event":"workflow_dispatch","status":"success"},
			{"id":8,"commit_sha":"head","workflow_id":"test-snapshot-files.yml","trigger_event":"push","event":"push","status":"success"},
			{"id":7,"commit_sha":"head","workflow_id":"test-snapshot-files.yml","trigger_event":"workflow_dispatch","status":"success"}]}`)
	})
	d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, err := d.DispatchSnapshotFiles(ctx, Repo{Owner: "org", Name: "app"}, "development", "head")
	if err != nil || requests.Load() != 1 || run.ID != "7" || run.HeadSHA != "head" || !run.Succeeded() {
		t.Fatalf("expected one source dispatch, got %d requests and run %+v: %v", requests.Load(), run, err)
	}
}
