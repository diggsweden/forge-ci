// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestPublisherRepositoryIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		writes         int32
	}{
		{"owned", `{"id":21}`, 1},
		{"recreated", `{"id":22}`, 0},
		{"missing identity", `{}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/lab/app", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tc.response)
			})
			mux.HandleFunc("PUT /repos/lab/app/actions/secrets/DEVELOPMENT_REGISTRY_TOKEN", func(w http.ResponseWriter, _ *http.Request) {
				writes.Add(1)
				w.WriteHeader(http.StatusNoContent)
			})
			d := ForgejoDriver{localAPI(t, labcontract.Forgejo, mux)}
			got, err := d.setPublisher(t.Context(), Repo{Owner: "lab", Name: "app", ID: 21}, "DEVELOPMENT_REGISTRY_TOKEN", "fixture")
			if writes.Load() != tc.writes || (err == nil) != (tc.writes == 1) || (got != "") != (err == nil) {
				t.Fatalf("unexpected publisher decision: writes=%d error=%v", writes.Load(), err)
			}
		})
	}
}
