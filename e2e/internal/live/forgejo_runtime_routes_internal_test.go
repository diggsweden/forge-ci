// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoRuntimeJobs_FirstAttemptInventory(t *testing.T) {
	const wrapper = `{"id":1,"name":"caller","run_id":7,"attempt":1,"task_id":11,"status":"success","runs_on":[]}`
	const build = `{"id":2,"name":"build","run_id":7,"attempt":1,"task_id":12,"status":"success","runs_on":["nested","native"]}`
	const smoke = `{"id":3,"name":"smoke","run_id":7,"attempt":1,"task_id":13,"status":"success","runs_on":["ordinary"]}`
	for _, tc := range []struct{ name, from, to string }{
		{"success", "", ""},
		{"other_run", `"run_id":7`, `"run_id":8`},
		{"retry", `"attempt":1`, `"attempt":2`},
		{"duplicate_id", `"id":3`, `"id":2`},
		{"missing_task", `"task_id":13`, `"task_id":null`},
		{"no_dispatch", `"task_id":13`, `"task_id":0`},
		{"failed", "success", "failure"},
		{"partial_labels", "ordinary", "nested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/lab/app/actions/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				_, _ = fmt.Fprintf(w, "[%s,%s,%s]", wrapper, build, strings.Replace(smoke, tc.from, tc.to, 1))
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			d.endpoint.Runners = labcontract.Runners{
				{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, Tags: []string{"ordinary"}},
				{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfileNestedContainer, Exclusive: true, Tags: []string{"nested", "native"}},
			}
			got, err := d.RuntimeJobs(t.Context(), RunResult{ID: "7", Repo: Repo{Owner: "lab", Name: "app"}})
			if calls.Load() != 1 {
				t.Fatalf("expected one inventory, got %d: %v", calls.Load(), err)
			}
			if tc.from != "" {
				if !errors.Is(err, ErrVerification) {
					t.Fatalf("expected invalid inventory, got %+v: %v", got, err)
				}

				return
			}
			if err != nil || !slices.Equal(got.Builders, []string{"build"}) || !slices.Equal(got.Ordinary, []string{"smoke"}) ||
				!slices.Equal(got.Callers, []string{"caller"}) {
				t.Fatalf("unexpected runtime inventory %+v: %v", got, err)
			}
		})
	}
}
