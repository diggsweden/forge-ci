// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labclient/labclienttest"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestObjectFormat_CleansUpOnlyAcknowledgedGitLabProjects(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		enabledPost bool
		enabledGet  bool
		replaced    bool
	}{
		{name: "accepted"},
		{name: "creation_refused", enabledPost: true},
		{name: "readback_refused", enabledGet: true},
		{name: "replacement_refused", enabledPost: true, replaced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			var name string
			var deleted bool
			server := labclienttest.NewServer(t, labcontract.GitLab, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()

				id, enabled := 41, tc.enabledGet
				switch {
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/projects"):
					var body struct {
						Name string `json:"name"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					name, enabled = body.Name, tc.enabledPost
					w.WriteHeader(http.StatusCreated)
				case !strings.HasSuffix(r.URL.Path, "/projects/41") || deleted:
					http.NotFound(w, r)

					return
				case r.Method == http.MethodDelete:
					deleted = true
					w.WriteHeader(http.StatusNoContent)

					return
				case tc.replaced:
					id = 42
				}
				if err := json.NewEncoder(w).Encode(map[string]any{
					"id": id, "path_with_namespace": "fixture-user/" + name, "visibility": "private",
					"repository_object_format": "sha256", "auto_devops_enabled": enabled,
				}); err != nil {
					t.Error(err)
				}
			}))
			session, err := labclient.OpenSession(labclient.SessionOptions{
				Account: "fixture", ContractFile: server.ContractFile, Namespace: "ex-",
				ClientOptions: []labclient.Option{labclient.WithHTTPClient(server.HTTPClient())},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(session.Close)
			driver, err := live.NewLabDriver(session, session.Endpoints()[0])
			if err != nil {
				t.Fatal(err)
			}
			repo, err := driver.CreateScratchRepo(t.Context(), "consumer", live.RepoOpts{ObjectFormat: "sha256", Private: true})
			if tc.enabledPost || tc.enabledGet {
				if !errors.Is(err, labcontract.ErrRequest) || repo.ID != 0 || errors.Is(err, labcontract.ErrOutsidePrefix) != tc.replaced {
					t.Fatalf("unexpected creation or cleanup result: id=%d, err=%v", repo.ID, err)
				}
			} else {
				if err != nil || repo.ID != 41 || repo.ObjectFormat != "sha256" || !strings.HasPrefix(repo.Name, session.RunPrefix()+"consumer-") {
					t.Fatalf("wrong scratch repository: id=%d, format=%q, err=%v", repo.ID, repo.ObjectFormat, err)
				}
				if err := driver.Cleanup(t.Context(), repo); err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if deleted == tc.replaced {
				t.Fatalf("deleted=%t, replacement=%t", deleted, tc.replaced)
			}
		})
	}
}
