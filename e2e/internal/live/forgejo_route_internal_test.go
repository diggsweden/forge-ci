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

func TestForgejoJobRoute_SingleSuccessfulTask(t *testing.T) {
	const task = `{"id":2,"name":"build (final, amd64)","run_id":7,"attempt":1,"task_id":3,"status":"success","runs_on":["builder"]}`
	for _, tc := range []struct {
		name, jobs string
		wantErr    bool
	}{
		{"matrix", task, false},
		{"duplicate", task + "," + strings.ReplaceAll(task, "final, amd64", "amd64, final"), true},
		{"wrong_route", strings.ReplaceAll(task, "builder", "ordinary"), true},
		{"no_task", strings.ReplaceAll(task, `"task_id":3`, `"task_id":0`), true},
		{"retry", strings.ReplaceAll(task, `"attempt":1`, `"attempt":2`), true},
		{"failed", strings.ReplaceAll(task, "success", "failure"), true},
		{"other_image", strings.ReplaceAll(task, "final", "other"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/lab/app/actions/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, "[%s]", tc.jobs)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			run := RunResult{ID: "7", Repo: Repo{Owner: "lab", Name: "app"}}
			err := d.VerifyJobRoute(t.Context(), run, []string{"builder"}, "build (amd64, final)", "build (final, amd64)")
			if tc.wantErr && !errors.Is(err, ErrVerification) || !tc.wantErr && err != nil {
				t.Fatalf("route: %v", err)
			}
		})
	}
}
