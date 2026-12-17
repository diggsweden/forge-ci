// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-github/v91/github"
)

func TestScratchRunsRequireTerminalEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/org/repo/actions/runs/7/attempts/2/jobs" {
			t.Errorf("unexpected job request %s", r.URL.Path)
		}
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	defer server.Close()
	api, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(new(server.URL+"/"), nil))
	if err != nil {
		t.Fatal(err)
	}
	s := githubScratch{actions: api.Actions}
	repo := Repo{Owner: "org", Name: "repo", ID: 42}
	seen := map[int64]scratchAttempt{}
	run := &github.WorkflowRun{ID: new(int64(7)), RunAttempt: new(2), Status: new("queued"),
		Repository: &github.Repository{ID: &repo.ID}, HeadSHA: new("head")}
	for _, runs := range [][]*github.WorkflowRun{{run}, nil} {
		if settled, err := s.scratchRunsSettled(t.Context(), t, repo, runs, seen); err != nil || settled {
			t.Fatalf("pending or missing writer: settled=%t err=%v", settled, err)
		}
	}
	run.RunAttempt = new(1)
	if _, err := s.scratchRunsSettled(t.Context(), t, repo, []*github.WorkflowRun{run}, seen); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a regressed attempt")
	}
	run.RunAttempt, run.Status = new(2), new("completed")
	if settled, err := s.scratchRunsSettled(t.Context(), t, repo, []*github.WorkflowRun{run}, seen); err == nil || settled {
		t.Fatal("pending observation substituted for terminal job evidence")
	}
}

func TestScratchPackageBlocksRepositoryDeletion(t *testing.T) {
	for _, failure := range []string{"inventory", "inventory_without_package", "package", "absent"} {
		t.Run(failure, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method != http.MethodGet:
					t.Errorf("unexpected mutation %s", r.Method)
				case r.URL.Path == "/repos/org/repo/actions/runs":
					switch failure {
					case "inventory_without_package":
						_, _ = fmt.Fprint(w, `{"total_count":1,"workflow_runs":[]}`)
					case "inventory":
						http.Error(w, "unavailable", http.StatusBadGateway)
					default:
						_, _ = fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
					}
				case r.URL.Path == "/orgs/org/packages/container/repo" && failure != "inventory":
					if failure == "absent" {
						http.NotFound(w, r)

						return
					}
					http.Error(w, "unavailable", http.StatusBadGateway)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			defer server.Close()
			api, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(new(server.URL+"/"), nil))
			if err != nil {
				t.Fatal(err)
			}
			repo := Repo{Owner: "org", Name: "repo", ID: 42}
			s := githubScratch{repoID: repo.ID, actions: api.Actions}
			if failure != "inventory_without_package" {
				s.pkg = &ScratchPackage{api: api, repo: repo, id: 7}
			}
			err = s.beforeDelete(t.Context(), t, repo)
			if failure == "inventory_without_package" && !errors.Is(err, ErrVerification) {
				t.Fatalf("incomplete run inventory must block deletion: %v", err)
			}
			if (err == nil) != (failure == "absent") {
				t.Fatalf("unexpected repository cleanup decision: %v", err)
			}
		})
	}
}

func TestScratchIndexRequiresConfirmedPackage(t *testing.T) {
	p := ScratchPackage{repo: Repo{Owner: "org", Name: "repo"}}
	for _, image := range []string{"ghcr.io/org/repo", "ghcr.io/org/other", "example.org/org/repo"} {
		ref, err := name.NewDigest(image+"@sha256:"+fmt.Sprintf("%064x", 1), name.StrictValidation)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Index(t.Context(), ref); !errors.Is(err, ErrMissingInput) {
			t.Fatalf("unexpected registry authority for %s: %v", image, err)
		}
		p.id = 7
	}
}

func TestScratchPackageRefusesReplacement(t *testing.T) {
	for _, changed := range []string{"package", "repository", "visibility", "lost-delete"} {
		t.Run(changed, func(t *testing.T) {
			deletes, restores := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/orgs/hanklankorg/packages/container/fci-parent-01234567" {
					restores++
					http.Error(w, "unexpected request", http.StatusBadRequest)

					return
				}
				if r.Method == http.MethodDelete {
					deletes++
					http.Error(w, "uncertain", http.StatusBadGateway)

					return
				}
				id, repo, visibility := 7, 42, "private"
				switch changed {
				case "package":
					id++
				case "repository":
					repo++
				case "visibility":
					visibility = "public"
				}
				if _, err := fmt.Fprintf(w, `{"id":%d,"name":"fci-parent-01234567","visibility":%q,"package_type":"container","owner":{"id":341275058},"repository":{"id":%d,"full_name":"hanklankorg/fci-parent-01234567"}}`, id, visibility, repo); err != nil {
					t.Errorf("write package response: %v", err)
				}
			}))
			defer server.Close()
			api, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(new(server.URL+"/"), nil))
			if err != nil {
				t.Fatal(err)
			}
			p := ScratchPackage{api: api, repo: Repo{Owner: "hanklankorg", Name: "fci-parent-01234567", ID: 42}, id: 7, restoreAllowed: true}
			if p.Restore(t.Context()) == nil || p.remove(t.Context()) == nil {
				t.Fatal("accepted changed identity or unconfirmed deletion")
			}
			want := 0
			if changed == "lost-delete" {
				want = 1
			}
			if deletes != want || restores != 0 {
				t.Fatalf("deletes=%d restores=%d", deletes, restores)
			}
		})
	}
}

func TestValidCleanupScopes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		scopes  map[string]bool
		restore bool
		want    bool
	}{
		{"read and delete", map[string]bool{"read:packages": true, "delete:packages": true}, false, true},
		{"read and delete cannot restore", map[string]bool{"read:packages": true, "delete:packages": true}, true, false},
		{"write implies read without restore", map[string]bool{"write:packages": true, "delete:packages": true}, false, true},
		{"write implies read with restore", map[string]bool{"write:packages": true, "delete:packages": true}, true, true},
		{"all three package scopes", map[string]bool{"read:packages": true, "write:packages": true, "delete:packages": true}, true, true},
		{"allows extra repo scope", map[string]bool{"write:packages": true, "delete:packages": true, "repo": true}, true, true},
		{"rejects missing delete", map[string]bool{"write:packages": true}, false, false},
	} {
		if got := validCleanupScopes(tc.scopes, tc.restore); got != tc.want {
			t.Errorf("%s: validCleanupScopes(%v, %t) = %t, want %t", tc.name, tc.scopes, tc.restore, got, tc.want)
		}
	}
}
