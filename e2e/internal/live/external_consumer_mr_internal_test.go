// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestConsumerMR_SourcePush(t *testing.T) {
	t.Parallel()
	pr := pushedPR{base: "main", baseSHA: "base", head: "consumer-trial", headSHA: "head"}
	for _, forge := range []labcontract.Forge{labcontract.GitLab, labcontract.Forgejo} {
		t.Run(string(forge), func(t *testing.T) {
			var pushes [][]string
			git := func(_ context.Context, _ string, args ...string) error {
				pushes = append(pushes, args)

				return nil
			}
			if err := pr.pushConsumerRefs(t.Context(), git, "dir", "remote", forge); err != nil {
				t.Fatal(err)
			}
			base := []string{"push", "--no-follow-tags", "remote", "base:refs/heads/main"}
			head := []string{"push", "--no-follow-tags"}
			if forge == labcontract.GitLab {
				head = append(head, "-o", "merge_request.create", "-o", "merge_request.target=main",
					"-o", "merge_request.title=test: consumer trial")
			}
			head = append(head, "remote", "head:refs/heads/consumer-trial")
			if len(pushes) != 2 || !slices.Equal(pushes[0], base) || !slices.Equal(pushes[1], head) {
				t.Fatalf("unexpected consumer pushes: %v", pushes)
			}
		})
	}
}

func TestConsumerMR_Inventory(t *testing.T) {
	t.Parallel()
	const mr = `{"iid":7,"state":"opened","source_branch":"consumer-trial","target_branch":"main","sha":"head"}`
	for _, tc := range []struct {
		name, rows string
		wantOK     bool
	}{
		{"staged", mr, true},
		{"duplicate", mr + "," + mr, false},
		{"closed", strings.Replace(mr, "opened", "closed", 1), false},
		{"other_source", strings.Replace(mr, "consumer-trial", "other", 1), false},
		{"other_target", strings.Replace(mr, "main", "other", 1), false},
		{"other_head", strings.Replace(mr, "head", "other", 1), false},
		{"missing_iid", strings.Replace(mr, "7", "0", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/repository/branches", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[{"name":"main","commit":{"id":"base"}},{"name":"consumer-trial","commit":{"id":"head"}}]`)
			})
			mux.HandleFunc("GET /projects/42/merge_requests", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "per_page=2" {
					t.Errorf("unexpected MR query %s", r.URL.RawQuery)
				}
				_, _ = fmt.Fprint(w, "["+tc.rows+"]")
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			pr := pushedPR{base: "main", baseSHA: "base", head: "consumer-trial", headSHA: "head"}
			iid, err := d.waitConsumerMR(t.Context(), d.projectURL(Repo{ID: 42}), pr)
			if tc.wantOK && (err != nil || iid != 7) || !tc.wantOK && !errors.Is(err, ErrVerification) {
				t.Fatalf("MR !%d: %v", iid, err)
			}
		})
	}
}

func TestConsumerMR_FirstPipeline(t *testing.T) {
	t.Parallel()
	const row = `{"id":7,"source":"merge_request_event","ref":"refs/merge-requests/1/head","sha":"head","status":"success"}`
	for _, tc := range []struct {
		name, rows string
		wantOK     bool
	}{
		{"one", row, true},
		{"two_same_head", row + "," + strings.Replace(row, "7", "8", 1), false},
		{"push", strings.Replace(row, "merge_request_event", "push", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/42/pipelines", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "per_page=2&sha=head&source=merge_request_event" {
					t.Errorf("unexpected pipeline query %s", r.URL.RawQuery)
				}
				_, _ = fmt.Fprint(w, "["+tc.rows+"]")
			})
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
			run, err := d.WaitForRun(t.Context(), Repo{ID: 42}, ExternalConsumer{Head: "head"}.Trigger())
			if tc.wantOK && (err != nil || run.ID != "7") || !tc.wantOK && !errors.Is(err, ErrVerification) {
				t.Fatalf("pipeline %s: %v", run.ID, err)
			}
		})
	}
}
