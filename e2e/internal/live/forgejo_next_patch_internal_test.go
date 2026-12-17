// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestForgejoNextPatch_OnlyPatchPublished(t *testing.T) {
	const cancelled = `{"id":7,"commit_sha":"old","status":"cancelled"}`
	const patch = `{"id":8,"commit_sha":"new","status":"success"}`
	const both = patch + "," + cancelled
	const released = `{"tag_name":"v0.1.1"}`
	for _, tc := range []struct {
		name, runs, releases string
		wantErr              bool
	}{
		{"recovered", both, released, false},
		{"resumed_original", patch + `,{"id":7,"commit_sha":"old","status":"success"}`, released, true},
		{"wrong_revision", cancelled + `,{"id":8,"commit_sha":"old","status":"success"}`, released, true},
		{"extra_run", both + `,{"id":9,"commit_sha":"new","status":"success"}`, released, true},
		{"published_original", both, released + `,{"tag_name":"v0.1.0"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/org/app/actions/runs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"workflow_runs":[%s]}`, tc.runs)
			})
			mux.HandleFunc("GET /repos/org/app/releases", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `[%s]`, tc.releases)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			repo := Repo{ID: 1, Owner: "org", Name: "app"}
			first := RunResult{Repo: repo, ID: "7", HeadSHA: "old"}
			next := RunResult{Repo: repo, ID: "8", HeadSHA: "new", Release: Release{TagName: "v0.1.1"}}
			err := d.VerifyNextPatchHistory(t.Context(), first, next)
			if tc.wantErr && !errors.Is(err, ErrVerification) || !tc.wantErr && err != nil {
				t.Fatalf("unexpected recovery verdict: %v", err)
			}
		})
	}
}
