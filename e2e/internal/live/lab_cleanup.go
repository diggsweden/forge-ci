// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

type cleanupJob struct{ run, job, attempt int64 }
type cleanupInventory map[cleanupJob]string

const cleanupChildSource = "parent_pipeline"

type cleanupReporter interface {
	cleanupInventory(ctx context.Context, repo Repo, inventory cleanupInventory) (bool, error)
}

// Copies of a lab repository share one cleanup order and one deadline. Keep
// the original acknowledged handle separate from caller-modified copies.
type labScratch struct {
	repo     Repo
	packages []packageCleanup
}

type packageCleanup struct {
	scope  string
	remove func(context.Context) error
}

// CleanupPackages registers only coordinates checked for absence by the caller.
// The scope is a public recovery label, never a request URL or credential.
func (repo Repo) CleanupPackages(t *testing.T, scope string, remove func(context.Context) error) {
	t.Helper()
	s, ok := repo.Handle.(*labScratch)
	if !ok || repo.ID <= 0 || s.repo.ID != repo.ID || s.repo.Owner != repo.Owner || s.repo.Name != repo.Name || scope == "" || remove == nil {
		t.Fatal("package cleanup requires the original scratch repository and exact scope")
	}
	t.Logf("scratch %s/%s id=%d package scope=%q", repo.Owner, repo.Name, repo.ID, scope)
	s.packages = append(s.packages, packageCleanup{scope, remove})
}

func (s *labScratch) cleanup(t *testing.T, ctx context.Context, driver ForgeDriver, settle bool) error {
	t.Helper()
	if settle {
		inspect, stop := context.WithTimeout(ctx, settlementLimit(ctx, driver.Name()))
		err := observeFailedLabRepo(inspect, t, driver, s.repo, len(s.packages) != 0)
		stop()
		if err != nil {
			for _, pkg := range s.packages {
				t.Logf("possible package leftover: %q", pkg.scope)
			}

			return fmt.Errorf("terminal inventory unconfirmed; retaining packages and repository for recovery: %w", cleanupCause(err))
		}
	}
	var failures []error
	for _, pkg := range s.packages {
		err := ctx.Err()
		if err == nil {
			err = pkg.remove(ctx)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("unresolved package %q: %w", pkg.scope, cleanupCause(err)))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return driver.Cleanup(ctx, s.repo)
}

func settlementLimit(ctx context.Context, forge string) time.Duration {
	if forge != string(labcontract.GitLab) || lanetime.Interrupted(ctx) {
		return time.Minute
	}
	// Leave time for package removal and repository deletion in the same budget.
	const reserve = 15 * time.Second
	limit := 2*time.Minute - reserve
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)-reserve)
	}

	return limit
}

// Provider errors can contain response bodies. Recovery needs only the
// registered coordinates and the class of failure.
func cleanupCause(err error) error {
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled, ErrHTTPStatus, ErrVerification, ErrUnsupported} {
		if errors.Is(err, cause) {
			return cause
		}
	}

	return ErrVerification
}

// A push can reach the forge even when the caller never receives a run ID.
// Wait for two matching terminal inventories. Do not replay the push or
// cancel a run inferred from a branch name.
func observeFailedLabRepo(ctx context.Context, t *testing.T, driver ForgeDriver, repo Repo, publisher bool) error {
	t.Helper()
	reporter, ok := driver.(cleanupReporter)
	if !ok {
		return ErrUnsupported
	}
	seen := cleanupInventory{}
	var previous, last cleanupInventory
	start := time.Now()
	// A second release can still be indexing while an earlier one already
	// looks terminal. Give publishers the same discovery window as hosted runs.
	discovery := start.Add(publisherDiscovery(publisher))

	err := observeLab(ctx, func() (bool, error) {
		current := cleanupInventory{}
		ready, err := reporter.cleanupInventory(ctx, repo, current)
		if err != nil {
			return false, err
		}
		last = current
		complete := seen.track(current, publisher)
		if !ready || !complete || time.Now().Before(discovery) {
			previous = nil

			return false, nil
		}
		if previous == nil || !maps.Equal(previous, current) {
			previous = current

			return false, nil
		}
		current.log(t, driver.Name(), repo.ID)

		return true, nil
	})
	if err != nil && driver.Name() == string(labcontract.GitLab) {
		t.Logf("[gitlab] repository=%d unsettled after %s: %s", repo.ID, time.Since(start).Round(time.Second), last.gitLabSummary(seen))
	}

	return err
}

func publisherDiscovery(publisher bool) time.Duration {
	if publisher {
		return 30 * time.Second
	}

	return 0
}

// Report one blocker from the last complete read, never arbitrary provider text.
func (inventory cleanupInventory) gitLabSummary(seen cleanupInventory) string {
	summary := fmt.Sprintf("records=%d missing=%d", len(inventory), len(seen)-len(inventory))
	var blocker cleanupJob
	var status string
	for key, value := range inventory {
		state, _, _ := strings.Cut(value, " ")
		if gitLabCleanupTerminal(state) || key.job < blocker.job {
			continue
		}
		blocker = key
		switch value {
		case gitlabRunning, gitlabManual, "created", "pending", "waiting_for_resource", "scheduled", "canceling":
			status = value
		default:
			status = "unrecognized"
		}
	}
	if blocker.run != 0 {
		summary += fmt.Sprintf(" run=%d job=%d status=%s", blocker.run, blocker.job, status)
	}

	return summary
}

// A writer disappearing from a later listing is not a terminal state.
func (seen cleanupInventory) track(current cleanupInventory, publisher bool) bool {
	maps.Copy(seen, current)

	return len(current) == len(seen) && (!publisher || len(current) != 0)
}

func (inventory cleanupInventory) log(t *testing.T, forge string, repoID int64) {
	t.Helper()
	t.Logf("[%s] repository=%d terminal run and job records=%d", forge, repoID, len(inventory))
	for key, status := range inventory {
		if status != conclusionSuccess && status != jobSkipped {
			t.Logf("run=%d job=%d attempt=%d status=%s", key.run, key.job, key.attempt, status)
		}
	}
}

func (d *ForgejoDriver) cleanupInventory(ctx context.Context, repo Repo, out cleanupInventory) (bool, error) {
	var identity struct{ ID int64 }
	if err := labGetJSON(ctx, d.client, d.repoURL(repo), &identity); err != nil {
		return false, err
	}
	if repo.ID <= 0 || identity.ID != repo.ID {
		return false, ErrVerification
	}
	var list struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/actions/runs?limit=20", &list); err != nil {
		return false, err
	}
	if list.Runs == nil || len(list.Runs) >= 20 {
		return false, ErrVerification
	}
	for _, run := range list.Runs {
		if ready, err := d.cleanupRun(ctx, repo, run, out); err != nil || !ready {
			return false, err
		}
	}

	return true, nil
}

func (d *ForgejoDriver) cleanupRun(ctx context.Context, repo Repo, run workflowRun, out cleanupInventory) (bool, error) {
	key := cleanupJob{run: run.ID}
	if run.ID <= 0 || run.CommitSHA == "" || out[key] != "" {
		return false, ErrVerification
	}
	out[key] = run.Status
	if !forgejoTerminal(run.Status) {
		return false, nil
	}
	jobs, err := d.runJobs(ctx, repo, strconv.FormatInt(run.ID, 10))
	if err != nil {
		return false, err
	}

	return out.recordForgejoJobs(run.ID, jobs)
}

func (out cleanupInventory) recordForgejoJobs(runID int64, jobs []forgeJob) (bool, error) {
	if len(jobs) == 0 {
		return false, nil
	}
	for _, job := range jobs {
		key := cleanupJob{runID, job.ID, job.Attempt}
		if job.Run != runID || job.ID <= 0 || job.Attempt <= 0 || out[key] != "" {
			return false, ErrVerification
		}
		out[key] = job.Status
		if !forgejoTerminal(job.Status) {
			return false, nil
		}
	}

	return true, nil
}

func (d *GitLabDriver) cleanupInventory(ctx context.Context, repo Repo, out cleanupInventory) (bool, error) {
	if repo.ID <= 0 {
		return false, ErrVerification
	}
	heads := map[int64]string{}
	ready := true
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	for _, source := range []string{"", "&source=" + cleanupChildSource} {
		var runs []gitlabPipeline
		if err := labGetJSON(ctx, d.client, project+"/pipelines?per_page=20"+source, &runs); err != nil {
			return false, err
		}
		terminal, err := out.recordPipelines(runs, heads, source != "")
		if err != nil {
			return false, err
		}
		ready = ready && terminal
	}
	// Project job IDs identify individual attempts, including retries.
	var jobs []checkJob
	if err := labGetJSON(ctx, d.client, project+"/jobs?per_page=100", &jobs); err != nil {
		return false, err
	}

	terminal, err := out.recordGitLabJobs(jobs, heads)

	return ready && terminal, err
}

func gitLabCleanupTerminal(status string) bool {
	return stopped(status) || status == conclusionSuccess
}

func (out cleanupInventory) recordPipelines(runs []gitlabPipeline, heads map[int64]string, child bool) (bool, error) {
	if runs == nil || len(runs) >= 20 {
		return false, ErrVerification
	}
	ready := true
	for _, run := range runs {
		key := cleanupJob{run: run.ID}
		if run.ID <= 0 || run.SHA == "" || run.Status == "" || out[key] != "" || (run.Source == cleanupChildSource) != child {
			return false, ErrVerification
		}
		out[key] = run.Status
		if !gitLabCleanupTerminal(run.Status) {
			ready = false
		}
		heads[run.ID] = run.SHA
	}

	return ready, nil
}

func (out cleanupInventory) recordGitLabJobs(jobs []checkJob, heads map[int64]string) (bool, error) {
	if jobs == nil || len(jobs) >= 100 {
		return false, ErrVerification
	}
	ready := true
	for _, job := range jobs {
		key := cleanupJob{run: job.Pipeline.ID, job: job.ID}
		if job.Status == "" || out[key] != "" || !job.belongsTo(strconv.FormatInt(key.run, 10), heads[key.run]) {
			return false, ErrVerification
		}
		out[key] = job.Status
		if !gitLabCleanupTerminal(job.Status) {
			ready = false

			continue
		}
		out[key] += job.cleanupDetails()
	}

	return ready, nil
}

// Keep the ZIP size even on partial pipelines, never the provider's filename.
func (job checkJob) cleanupDetails() string {
	var details string
	if code := job.failureCode(); job.Status == gitlabFailed && code != "" {
		details = " reason=" + code
	}
	if size := job.ArtifactsFile.Size; size > 0 {
		details += " archive_bytes=" + strconv.FormatInt(size, 10)
	}

	return details
}
