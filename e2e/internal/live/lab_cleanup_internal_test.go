// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

type cleanupProbe struct {
	ForgeDriver
	ready   bool
	err     error
	reads   int
	deleted []int64
	probe   func(cleanupInventory) bool
}

func (*cleanupProbe) Name() string { return "lab" }

func (*cleanupProbe) CreateScratchRepo(context.Context, string, RepoOpts) (Repo, error) {
	return Repo{Owner: "lab", Name: "scratch", ID: 42}, nil
}

func (d *cleanupProbe) Cleanup(_ context.Context, repo Repo) error {
	d.deleted = append(d.deleted, repo.ID)

	return nil
}

func (d *cleanupProbe) cleanupInventory(_ context.Context, _ Repo, out cleanupInventory) (bool, error) {
	d.reads++
	if d.probe != nil {
		return d.probe(out), nil
	}
	out[cleanupJob{run: 1}] = conclusionFailure

	return d.ready, d.err
}

func TestGitLabCleanupReportsOnlyKnownFailureCodes(t *testing.T) {
	t.Parallel()
	job := checkJob{handoffJob: handoffJob{ID: 5812, Status: gitlabFailed}}
	job.Pipeline.ID, job.Pipeline.SHA, job.Commit.ID = 1836, "abc", "abc"
	for reason, want := range map[string]string{
		"runner_system_failure": "failed reason=runner_system_failure",
		"untrusted\nmessage":    "failed",
	} {
		job.FailureReason = reason
		out := cleanupInventory{}
		ready, err := out.recordGitLabJobs([]checkJob{job}, map[int64]string{1836: "abc"})
		if err != nil || !ready || out[cleanupJob{run: 1836, job: 5812}] != want {
			t.Fatalf("unexpected terminal inventory: %v, %v", out, err)
		}
	}
}

func TestGitLabCleanupReportsArchiveSize(t *testing.T) {
	t.Parallel()
	var job checkJob
	if err := json.Unmarshal([]byte(`{"id":6071,"status":"success","pipeline":{"id":1862,"sha":"abc"},
		"commit":{"id":"abc"},"artifacts_file":{"filename":"private.zip","size":472235734}}`), &job); err != nil {
		t.Fatal(err)
	}
	out := cleanupInventory{}
	ready, err := out.recordGitLabJobs([]checkJob{job}, map[int64]string{1862: "abc"})
	if err != nil || !ready || out[cleanupJob{run: 1862, job: 6071}] != "success archive_bytes=472235734" {
		t.Fatalf("unexpected archive inventory: %v, %v", out, err)
	}
}

type gitLabCleanupProbe struct {
	GitLabDriver
	deleted []int64
}

func (d *gitLabCleanupProbe) Cleanup(_ context.Context, repo Repo) error {
	d.deleted = append(d.deleted, repo.ID)

	return nil
}

func TestGitLabCleanup_Settlement(t *testing.T) {
	for _, tc := range []struct {
		name         string
		active       time.Duration
		disappears   string
		interrupted  bool
		interruptAge time.Duration
		parentUsed   time.Duration
		wantWait     time.Duration
		wantDelete   bool
	}{
		{name: "concurrent_jobs", active: 90 * time.Second, wantWait: 92 * time.Second, wantDelete: true},
		{name: "later_pipeline_missing", active: time.Second, disappears: "pipeline", wantWait: 105 * time.Second},
		{name: "later_job_missing", active: time.Second, disappears: "job", wantWait: 105 * time.Second},
		{name: "shorter_parent", active: time.Hour, parentUsed: 40 * time.Second, wantWait: 65 * time.Second},
		{name: "still_active", active: time.Hour, wantWait: 105 * time.Second},
		{name: "interrupted", active: 90 * time.Second, interrupted: true, wantWait: time.Minute},
		{name: "late_interruption_cleanup", active: time.Hour, interrupted: true, interruptAge: 2 * time.Minute, wantWait: 50 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var budget lanetime.Budget
				work := budget.WithBudget(t.Context())
				if tc.interrupted {
					budget.Interrupt(time.Now().Add(-tc.interruptAge))
				}
				ctx, cancel := lanetime.CleanupContext(work, 2*time.Minute)
				defer cancel()
				time.Sleep(tc.parentUsed)
				start := time.Now()
				transport := seedTransport(func(req *http.Request) (*http.Response, error) {
					status := gitlabRunning
					if time.Since(start) >= tc.active {
						status = conclusionSuccess
					}
					// The pipeline may look terminal before its jobs do.
					if time.Since(start) >= time.Minute && req.URL.Path == "/projects/42/pipelines" {
						status = conclusionSuccess
					}
					body := cleanupListing(t, req, status, tc.disappears)

					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				d := &gitLabCleanupProbe{}
				d.endpoint = labcontract.Endpoint{Forge: labcontract.GitLab, APIBaseURL: "https://gitlab.invalid"}
				d.client = testAPI{&http.Client{Transport: transport}}
				s := labScratch{repo: Repo{ID: 42}}
				err := s.cleanup(t, ctx, d, true)
				if wait := time.Since(start); wait != tc.wantWait {
					t.Fatalf("waited %s, want %s: %v", wait, tc.wantWait, err)
				}
				if tc.wantDelete {
					if err != nil || len(d.deleted) != 1 || d.deleted[0] != 42 {
						t.Fatalf("settled cleanup: deleted=%v err=%v", d.deleted, err)
					}
				} else if !errors.Is(err, context.DeadlineExceeded) || len(d.deleted) != 0 {
					t.Fatalf("unconfirmed cleanup: deleted=%v err=%v", d.deleted, err)
				}
			})
		})
	}
}

func cleanupListing(t *testing.T, req *http.Request, status, disappears string) string {
	t.Helper()
	if req.Method != http.MethodGet {
		t.Fatalf("unexpected cleanup method: %s", req.Method)
	}
	switch req.URL.Path {
	case "/projects/42/pipelines":
		if req.URL.Query().Get("source") == cleanupChildSource {
			return `[]`
		}
		first := fmt.Sprintf(`{"id":7,"sha":"abc","status":%q}`, status)
		if status == conclusionSuccess && disappears == "pipeline" {
			return "[" + first + "]"
		}

		return "[" + first + `,{"id":8,"sha":"def","status":"success"}]`
	case "/projects/42/jobs":
		const job = `{"id":%d,"status":%q,"pipeline":{"id":7,"sha":"abc"},"commit":{"id":"abc"}}`
		first := fmt.Sprintf(job, 11, status)
		if status == conclusionSuccess && disappears == "job" {
			return "[" + first + "]"
		}

		return "[" + first + "," + fmt.Sprintf(job, 12, status) + "]"
	default:
		t.Fatalf("unexpected inventory path: %s", req.URL.Path)

		return ""
	}
}

func TestGitLabCleanup_RedactedSummary(t *testing.T) {
	current := cleanupInventory{{run: 7}: gitlabRunning, {run: 7, job: 11}: "private\nresponse"}
	seen := cleanupInventory{{run: 8}: gitlabRunning}
	seen.track(current, false)
	if got := current.gitLabSummary(seen); got != "records=2 missing=1 run=7 job=11 status=unrecognized" {
		t.Fatalf("unexpected cleanup summary: %q", got)
	}
}

func TestLabCleanup_RequiresConfirmedTerminalInventory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		ready   bool
		err     error
		wantErr error
	}{
		{name: "active_until_timeout", wantErr: context.DeadlineExceeded},
		{name: "identity_mismatch", err: ErrVerification, wantErr: ErrVerification},
		{name: "stable_terminal", ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &cleanupProbe{ready: tc.ready, err: tc.err}
				s := labScratch{repo: Repo{ID: 42}}
				err := s.cleanup(t, t.Context(), d, true)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("cleanup: got %v, want %v", err, tc.wantErr)
				}
				if tc.wantErr != nil {
					if len(d.deleted) != 0 {
						t.Fatalf("deleted unconfirmed repositories: %v", d.deleted)
					}

					return
				}
				if d.reads != 2 || len(d.deleted) != 1 || d.deleted[0] != 42 {
					t.Fatalf("expected two observations then deletion of 42; reads=%d deleted=%v", d.reads, d.deleted)
				}
			})
		})
	}
}

func TestLabCleanup_InterruptedPublisher(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var budget lanetime.Budget
		work, cancel := context.WithCancel(budget.WithBudget(t.Context()))
		start := time.Now()
		published, removed := false, false
		d := &cleanupProbe{probe: func(out cleanupInventory) bool {
			out[cleanupJob{run: 1}] = conclusionSuccess
			// A later writer appears after two identical older inventories.
			if time.Since(start) < 6*time.Second {
				return true
			}
			if time.Since(start) < 34*time.Second {
				return false
			}
			published = true
			out[cleanupJob{run: 2}] = conclusionFailure

			return true
		}}
		t.Cleanup(func() {
			if !removed || len(d.deleted) != 1 || d.deleted[0] != 42 {
				t.Fatalf("late publication removed=%t repositories=%v", removed, d.deleted)
			}
		})
		repo := NewScratchRepo(work, t, d, "publisher", RepoOpts{})
		repo.CleanupPackages(t, "npm @lab/example@1.0.0", func(ctx context.Context) error {
			if !published || len(d.deleted) != 0 || ctx.Err() != nil || time.Since(start) < 36*time.Second {
				t.Fatal("package cleanup did not follow two settled observations before deletion")
			}
			removed = true

			return nil
		})
		// Interrupt without failing the test. The work context itself also
		// gets cancelled on normal completion, so it cannot identify this case.
		budget.Interrupt(start)
		cancel()
	})
}

func TestLabCleanup_UnconfirmedPublisherRetainsEverything(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"empty_inventory", nil},
		{"missing_writer", nil},
		{"failed_lookup", fmt.Errorf("private response body: %w", ErrHTTPStatus)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &cleanupProbe{err: tc.err}
				switch tc.name {
				case "empty_inventory":
					d.probe = func(cleanupInventory) bool { return true }
				case "missing_writer":
					d.probe = func(out cleanupInventory) bool {
						out[cleanupJob{run: 1}] = conclusionSuccess
						if d.reads == 1 {
							out[cleanupJob{run: 2}] = forgejoRunning

							return false
						}

						return true
					}
				}
				s := labScratch{repo: Repo{ID: 42}, packages: []packageCleanup{{"maven fixture", func(context.Context) error {
					t.Fatal("queried packages before confirming writer state")

					return nil
				}}}}
				err := s.cleanup(t, t.Context(), d, true)
				if err == nil || len(d.deleted) != 0 || strings.Contains(err.Error(), "private response") {
					t.Fatalf("unconfirmed inventory: err=%v deleted=%v", err, d.deleted)
				}
			})
		})
	}
}

func TestLabCleanup_PackagesShareRemainingGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var budget lanetime.Budget
		start := time.Now()
		budget.Interrupt(start)
		work := budget.WithBudget(t.Context())
		time.Sleep(2 * time.Minute)
		ctx, cancel := lanetime.CleanupContext(work, 2*time.Minute)
		defer cancel()
		d := &cleanupProbe{ready: true}
		s := labScratch{repo: Repo{ID: 42}, packages: []packageCleanup{
			{"first", func(ctx context.Context) error {
				<-ctx.Done()

				return ctx.Err()
			}},
			{"second", func(context.Context) error {
				t.Fatal("renewed cleanup budget")

				return nil
			}},
		}}
		err := s.cleanup(t, ctx, d, true)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "second") ||
			len(d.deleted) != 0 || time.Since(start) != 2*time.Minute+50*time.Second {
			t.Fatalf("cleanup borrowed audit time or lost recovery scope: %v", err)
		}
	})
}

func TestLabCleanup_ExactRecoveryCoordinates(t *testing.T) {
	d := &ForgejoDriver{labDriver{endpoint: labcontract.Endpoint{Forge: labcontract.Forgejo}}}
	repo := Repo{ID: 42, Owner: "lab", Name: "fci-example"}
	for _, tc := range []struct {
		pkg  OwnerPackage
		want string
	}{
		{d.MavenPackage(repo), "owner=lab type=maven name=se.digg.e2e.r42:e2e-maven-lib version=0.1.0"},
		{d.GradlePackage(repo), "owner=lab type=maven name=org.example.fixture:hello-gradle-library version=0.1.42"},
		{d.NPMPackage(repo), "owner=lab type=npm name=@lab/fci-module-42 version=0.1.0"},
	} {
		if got := tc.pkg.Coordinate(); got != tc.want {
			t.Errorf("coordinate %q, want %q", got, tc.want)
		}
	}
}
