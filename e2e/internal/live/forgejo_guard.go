// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type packageIdentity struct {
	ID                  int64
	Type, Name, Version string
	Repository          struct {
		ID   int64
		Name string
	}
}

// PackageInventory includes unlinked packages, which a project query would miss.
type PackageInventory map[int64]packageIdentity

// OwnerInventory snapshots the exclusive scratch account before a scenario.
func (d *ForgejoDriver) OwnerInventory(ctx context.Context) (PackageInventory, error) {
	base := strings.TrimRight(d.endpoint.APIBaseURL, "/") + "/packages/" + url.PathEscape(d.endpoint.Owner())
	all := make(map[int64]packageIdentity)
	for page := 1; page <= 100; page++ {
		var rows []packageIdentity
		if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s?limit=50&page=%d", base, page), &rows); err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, ErrVerification
		}
		for _, row := range rows {
			if _, duplicate := all[row.ID]; duplicate || row.ID <= 0 {
				return nil, ErrVerification
			}
			all[row.ID] = row
		}
		if len(rows) == 0 {
			return all, nil
		}
	}

	return nil, ErrVerification
}

type forgeJob struct {
	ID, Attempt  int64
	Name, Status string
	Run          int64           `json:"run_id"`
	Task         *int64          `json:"task_id"`
	Labels       []string        `json:"runs_on"`
	Needs        []string        `json:"needs"`
	Steps        json.RawMessage `json:"steps"`
}

const (
	prepareReleaseCommit = "Prepare: release commit and tag"
	releaseSummary       = "Summary: release"
)

func preparationJobs(versionJob string) []string {
	return []string{"Check: release settings", "Check: release API token", "Prepare: version plan",
		"Prepare: changelog", versionJob}
}

func settingsJob(jobs []forgeJob, run string, labels []string) (int64, error) {
	var wrapper bool
	var id int64
	seen := make(map[int64]bool)
	for _, job := range jobs {
		if !job.firstAttempt(run) || seen[job.ID] {
			return 0, fmt.Errorf("invalid job %d %q attempt=%d run=%d: %w", job.ID, job.Name, job.Attempt, job.Run, ErrVerification)
		}
		seen[job.ID] = true
		// Forgejo gives the workflow_call wrapper a bookkeeping task but
		// no runner labels. Only the named caller may have this shape.
		if job.caller() {
			wrapper = true

			continue
		}
		if job.withheld() {
			continue
		}
		if id != 0 || !job.failedSettings(labels) {
			return 0, fmt.Errorf("unexpected dispatch %q status=%s task=%d labels=%v: %w", job.Name, job.Status, *job.Task, job.Labels, ErrVerification)
		}
		id = job.ID
	}
	if !wrapper || id == 0 {
		return 0, fmt.Errorf("missing caller or settings job: %w", ErrVerification)
	}

	return id, nil
}

func (j forgeJob) firstAttempt(run string) bool {
	return j.Task != nil && j.ID > 0 && j.Attempt == 1 && strconv.FormatInt(j.Run, 10) == run
}

func (j forgeJob) withheld() bool {
	// runs_on is the requested route, not proof a runner took the job.
	return *j.Task == 0 && (j.Status == jobSkipped || j.Status == "blocked" || j.Status == forgejoCancelled)
}

func (j forgeJob) caller() bool {
	return j.Name == "prepare-release-missing-secret" && len(j.Labels) == 0 && j.Status == conclusionFailure
}

func (j forgeJob) failedSettings(labels []string) bool {
	return j.Name == "Check: release settings" && j.ran(conclusionFailure, labels)
}

func (j forgeJob) ran(status string, labels []string) bool {
	return j.Task != nil && *j.Task > 0 && j.Status == status && slices.Equal(j.Labels, labels)
}

// VerifyReleaseRefusal binds the diagnostic to the rejecting task, rather
// than a caller's combined failure log. Downstream work must not dispatch.
func (d *ForgejoDriver) VerifyReleaseRefusal(ctx context.Context, run RunResult, before PackageInventory, labels []string, reason, rejected string, withheld ...string) error {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return err
	}
	job, err := refusalJob(jobs, run.ID, labels, rejected, withheld)
	if err != nil {
		return err
	}
	trace, err := d.jobLog(ctx, run.Repo, job)
	if err != nil {
		return err
	}
	if !releaseRefused(trace, rejected, reason) {
		return fmt.Errorf("missing or contradictory refusal in %s: %w", rejected, ErrVerification)
	}
	if err := d.verifyEmpty(ctx, d.repoURL(run.Repo)+"/releases"); err != nil {
		return err
	}

	return d.VerifyOwnerInventory(ctx, before)
}

func releaseRefused(trace, rejected, reason string) bool {
	if rejected == prepareReleaseCommit &&
		(strings.Contains(trace, "Release request signature verified") ||
			strings.Contains(trace, "Release request validated WITHOUT signature verification")) {
		return false
	}

	if rejected == prepareReleaseCommit && reason == "error: no signature found" {
		_, trace, _ = strings.Cut(trace, "verify-release-request: verify release request SSH signature:")
	}

	return reason != "" && strings.Contains(trace, reason)
}

// These gates expect a single attempt and no repeated matrix names.
func firstJobsByName(jobs []forgeJob, run string) (map[string]forgeJob, error) {
	byName := make(map[string]forgeJob, len(jobs))
	ids := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		if !job.firstAttempt(run) || ids[job.ID] || byName[job.Name].ID != 0 {
			return nil, fmt.Errorf("invalid or repeated job %d in run %s: %w", job.ID, run, ErrVerification)
		}
		ids[job.ID] = true
		byName[job.Name] = job
	}

	return byName, nil
}

func refusalJob(jobs []forgeJob, run string, labels []string, rejected string, withheld []string) (forgeJob, error) {
	byName, err := firstJobsByName(jobs, run)
	if err != nil {
		return forgeJob{}, err
	}
	if !byName[rejected].ran(conclusionFailure, labels) {
		return forgeJob{}, fmt.Errorf("expected failed task %q: %w", rejected, ErrVerification)
	}
	for _, name := range withheld {
		job, ok := byName[name]
		if !ok {
			return forgeJob{}, fmt.Errorf("missing withheld job %q: %w", name, ErrVerification)
		}
		if rejected == prepareReleaseCommit && name == "Publish: signed release" {
			if err := checkRefusedRequest(byName, labels); err != nil {
				return forgeJob{}, err
			}
		} else if !job.withheld() {
			return forgeJob{}, fmt.Errorf("expected withheld job %q, id=%d status=%q task=%d: %w", name, job.ID, job.Status, *job.Task, ErrVerification)
		}
	}

	return byName[rejected], nil
}

func (j forgeJob) unexpandedPublisher(extraNeeds ...string) bool {
	want := append([]string{"build", "prepare"}, extraNeeds...)
	slices.Sort(want)

	return len(j.Labels) == 0 && slices.Equal(slices.Sorted(slices.Values(j.Needs)), want)
}

// Forgejo 17's tryHandleWorkflowCallOuterJob creates a placeholder task even
// when a failed dependency prevents expansion. The unexpanded caller still
// needs prepare and build, has no runner, and has no inner jobs in the run.
func checkRefusedRequest(jobs map[string]forgeJob, labels []string) error {
	const publish = "Publish: signed release"
	for _, name := range []string{"Prepare: release", publish} {
		job := jobs[name]
		if job.Status != conclusionFailure || len(job.Labels) != 0 || *job.Task <= 0 {
			return fmt.Errorf("expected failed runnerless caller %q: %w", name, ErrVerification)
		}
	}
	if !jobs[publish].unexpandedPublisher() {
		return fmt.Errorf("expected unexpanded publication caller, got %d dependencies: %w", len(jobs[publish].Needs), ErrVerification)
	}
	// Only the rejecting task, the two callers, the withheld build and
	// these successful jobs may exist. Even a skipped signing job is extra.
	success := append(preparationJobs("Prepare: version"), releaseSummary)
	for _, name := range success {
		if !jobs[name].ran(conclusionSuccess, labels) {
			return fmt.Errorf("expected successful task %q: %w", name, ErrVerification)
		}
	}
	if len(jobs) != len(success)+4 {
		return fmt.Errorf("unexpected request job inventory (%d jobs): %w", len(jobs), ErrVerification)
	}

	return nil
}

// VerifyQualityGate checks that only a passing gate dispatched its dependent job.
func (d *ForgejoDriver) VerifyQualityGate(ctx context.Context, run RunResult, labels []string, isolation bool, markers ...string) error {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return err
	}
	gate, err := qualityJobs(jobs, run, labels, isolation)
	if err != nil {
		return err
	}

	return d.verifyGateLog(ctx, run.Repo, gate, markers)
}

func qualityJobs(jobs []forgeJob, run RunResult, labels []string, isolation bool) (forgeJob, error) {
	byName, err := firstJobsByName(jobs, run.ID)
	if err != nil {
		return forgeJob{}, err
	}
	if isolation {
		const name = "Verify consumer release isolation"
		if !byName[name].ran(conclusionSuccess, labels) {
			return forgeJob{}, fmt.Errorf("independent release isolation did not pass: %w", ErrVerification)
		}
		delete(byName, name)
	}
	gate := byName["Quality checks"]
	if len(byName) != 2 || !gate.ran(run.Conclusion, labels) {
		return forgeJob{}, fmt.Errorf("unexpected quality jobs or gate status %s: %w", gate.Status, ErrVerification)
	}

	return gate, byName["Verify PR head"].verifyDependency(run.Succeeded(), labels)
}

func (d *ForgejoDriver) verifyGateLog(ctx context.Context, repo Repo, gate forgeJob, markers []string) error {
	if len(markers) == 0 {
		return nil
	}
	log, err := d.jobLog(ctx, repo, gate)
	if err != nil {
		return err
	}
	for _, marker := range markers {
		if !strings.Contains(log, marker) {
			return fmt.Errorf("gate job %d missing %q: %w", gate.ID, marker, ErrVerification)
		}
	}

	return nil
}

func (j forgeJob) verifyDependency(success bool, labels []string) error {
	if j.Name != "Verify PR head" {
		return fmt.Errorf("unexpected dependent job %q: %w", j.Name, ErrVerification)
	}
	if success && j.ran(conclusionSuccess, labels) || !success && j.withheld() {
		return nil
	}

	return fmt.Errorf("dependent job status=%s task=%d: %w", j.Status, *j.Task, ErrVerification)
}

func missingRegistryOnly(log string) bool {
	names := regexp.MustCompile(`-\s+(RELEASE_[A-Z0-9_]+)`).FindAllStringSubmatch(log, -1)
	if len(names) != 1 || names[0][1] != "RELEASE_REGISTRY_TOKEN" || !strings.Contains(log, "ERROR: missing required secrets:") {
		return false
	}
	for _, forbidden := range []string{"acceptance-present-not-a-credential", "All required secrets are configured.", "Checkout layer helpers at the caller's pin", "Checkout consumer repository at release request tag"} {
		if strings.Contains(log, forbidden) {
			return false
		}
	}

	return true
}

// VerifyMissingSecret requires a first-attempt refusal before checkout or publication.
func (d *ForgejoDriver) VerifyMissingSecret(ctx context.Context, repo Repo, run RunResult, labels []string) error {
	jobs, err := d.runJobs(ctx, repo, run.ID)
	if err != nil {
		return err
	}
	id, err := settingsJob(jobs, run.ID, labels)
	if err != nil {
		return err
	}
	log, err := d.jobLog(ctx, repo, forgeJob{ID: id, Attempt: 1})
	if err != nil {
		return err
	}
	if run.Conclusion != conclusionFailure || !missingRegistryOnly(log) {
		return fmt.Errorf("job %d did not safely refuse exactly the missing registry token: %w", id, ErrVerification)
	}

	return nil
}

// VerifyUnpublished checks the entire account and the exact scratch repository.
// For PR fixtures the only change from main is the single pushed head commit.
func (d *ForgejoDriver) VerifyUnpublished(ctx context.Context, run RunResult, trigger Trigger, before PackageInventory, artifacts ...string) (map[string]int64, error) {
	repo := run.Repo
	if before == nil || repo.Owner != d.endpoint.Owner() || run.HeadSHA == "" || run.ID == "" {
		return nil, ErrMissingInput
	}
	base := d.repoURL(repo)
	if err := d.verifyUnpublishedBranches(ctx, run, trigger); err != nil {
		return nil, err
	}
	if err := d.verifyEmpty(ctx, base+"/tags", base+"/releases"); err != nil {
		return nil, err
	}
	if err := d.VerifyNoReleaseAuthority(ctx, repo); err != nil {
		return nil, err
	}
	if err := d.VerifyOwnerInventory(ctx, before); err != nil {
		return nil, err
	}

	return d.RunArtifacts(ctx, run, artifacts...)
}

// VerifyNoReleaseAuthority rejects deploy keys and workflow secrets.
func (d *ForgejoDriver) VerifyNoReleaseAuthority(ctx context.Context, repo Repo) error {
	base := d.repoURL(repo)

	return d.verifyEmpty(ctx, base+"/keys", base+"/actions/secrets")
}

func (d *ForgejoDriver) verifyUnpublishedBranches(ctx context.Context, run RunResult, trigger Trigger) error {
	base := d.repoURL(run.Repo)
	if trigger.Kind != TriggerPR {
		return d.verifyBranches(ctx, base, map[string]string{trigger.BaseBranch: run.HeadSHA})
	}
	if err := d.VerifyOnlyRun(ctx, run); err != nil {
		return err
	}
	trigger.HeadSHA = run.HeadSHA
	parent, err := d.verifyOpenPR(ctx, base, trigger, run.Repo.openedPR)
	if err != nil {
		return err
	}

	return d.verifyBranches(ctx, base, map[string]string{trigger.BaseBranch: parent, trigger.Branch: run.HeadSHA})
}

// RunArtifacts checks the complete native inventory before exposing IDs.
func (d *ForgejoDriver) RunArtifacts(ctx context.Context, run RunResult, artifacts ...string) (map[string]int64, error) {
	path := d.repoURL(run.Repo) + "/actions/runs/" + url.PathEscape(run.ID)

	return d.verifyRunArtifacts(ctx, path+"/artifacts", artifacts)
}

// RunArtifactZip retrieves one named handoff among a run's other artifacts.
func (d *ForgejoDriver) RunArtifactZip(ctx context.Context, run RunResult, name string, limit int64) ([]byte, error) {
	path := d.repoURL(run.Repo) + "/actions/runs/" + url.PathEscape(run.ID)
	ids, err := d.runArtifactIDs(ctx, path+"/artifacts")
	if err != nil {
		return nil, err
	}
	if ids[name] == 0 {
		return nil, fmt.Errorf("missing run artifact %q: %w", name, ErrVerification)
	}

	return d.ArtifactZip(ctx, run.Repo, ids[name], limit)
}

// VerifyDevelopmentRefs checks both the dispatch and selected source refs.
func (d *ForgejoDriver) VerifyDevelopmentRefs(ctx context.Context, repo Repo, branches map[string]string) error {
	base := d.repoURL(repo)
	if err := d.waitForHeads(ctx, base+"/branches", branches); err != nil {
		return err
	}

	return d.verifyEmpty(ctx, base+"/tags", base+"/releases")
}

// VerifySnapshotRefs rejects changes to the source branch or release state.
func (d *ForgejoDriver) VerifySnapshotRefs(ctx context.Context, run RunResult, branch string) error {
	return d.VerifyDevelopmentRefs(ctx, run.Repo, map[string]string{branch: run.HeadSHA})
}

// VerifyJobSet requires exactly one successful routed task per expected job.
func (d *ForgejoDriver) VerifyJobSet(ctx context.Context, run RunResult, labels []string, names ...string) error {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return err
	}
	if len(jobs) == 0 || len(jobs) != len(names) {
		return fmt.Errorf("expected %d jobs, got %d: %w", len(names), len(jobs), ErrVerification)
	}
	seen := map[string]bool{}
	for _, job := range jobs {
		if !slices.Contains(names, job.Name) || seen[job.Name] || !job.firstAttempt(run.ID) || !job.ran(conclusionSuccess, labels) {
			return fmt.Errorf("unexpected job or route for %s: %w", job.Name, ErrVerification)
		}
		seen[job.Name] = true
	}

	return nil
}

// VerifyJobRoute requires exactly one successful task across the supplied names.
func (d *ForgejoDriver) VerifyJobRoute(ctx context.Context, run RunResult, labels []string, names ...string) error {
	_, err := d.successfulJob(ctx, run, labels, names...)

	return err
}

func (d *ForgejoDriver) successfulJob(ctx context.Context, run RunResult, labels []string, names ...string) (forgeJob, error) {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return forgeJob{}, err
	}
	var selected forgeJob
	for _, job := range jobs {
		if slices.Contains(names, job.Name) {
			if selected.ID != 0 || !job.firstAttempt(run.ID) || !job.ran(conclusionSuccess, labels) {
				return forgeJob{}, fmt.Errorf("unexpected task or route for %q: %w", job.Name, ErrVerification)
			}
			selected = job
		}
	}
	if selected.ID == 0 {
		return forgeJob{}, fmt.Errorf("missing job matching %q: %w", names, ErrVerification)
	}

	return selected, nil
}

// VerifyJobMarker checks one actual task without returning its sensitive trace.
func (d *ForgejoDriver) VerifyJobMarker(ctx context.Context, run RunResult, name, marker string, labels []string) error {
	if marker == "" {
		return ErrVerification
	}
	selected, err := d.successfulJob(ctx, run, labels, name)
	if err != nil {
		return err
	}

	return d.verifyGateLog(ctx, run.Repo, selected, []string{marker})
}

func (d *ForgejoDriver) verifyRunArtifacts(ctx context.Context, endpoint string, want []string) (map[string]int64, error) {
	ids, err := d.runArtifactIDs(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if len(ids) != len(want) {
		return nil, fmt.Errorf("expected run artifacts %v, got %d: %w", want, len(ids), ErrVerification)
	}
	for name := range ids {
		if !slices.Contains(want, name) {
			return nil, fmt.Errorf("unexpected artifact %q: %w", name, ErrVerification)
		}
	}

	return ids, nil
}

type runArtifact struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size_in_bytes"`
	Expired *bool  `json:"expired"`
}

func (a runArtifact) available() bool {
	return a.Name != "" && a.ID > 0 && a.Size > 0 && a.Expired != nil && !*a.Expired
}

func (d *ForgejoDriver) runArtifactIDs(ctx context.Context, endpoint string) (map[string]int64, error) {
	var rows []runArtifact
	if err := labGetJSON(ctx, d.client, endpoint, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, ErrVerification
	}
	ids := make(map[string]int64, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if !row.available() || ids[row.Name] != 0 || seen[row.ID] {
			return nil, fmt.Errorf("unexpected or unavailable artifact %q: %w", row.Name, ErrVerification)
		}
		seen[row.ID] = true
		ids[row.Name] = row.ID
	}

	return ids, nil
}

// ArtifactZip downloads a bounded archive by its run inventory ID.
func (d *ForgejoDriver) ArtifactZip(ctx context.Context, repo Repo, id, limit int64) ([]byte, error) {
	return labGetBytes(ctx, d.client, fmt.Sprintf("%s/actions/artifacts/%d/zip", d.repoURL(repo), id), limit)
}

// CommitEpoch reads the pushed commit's timestamp independently of the plan.
func (d *ForgejoDriver) CommitEpoch(ctx context.Context, repo Repo, head string) (int64, error) {
	var commit struct {
		SHA    string
		Commit struct{ Committer struct{ Date time.Time } }
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/git/commits/"+url.PathEscape(head), &commit); err != nil {
		return 0, err
	}
	if commit.SHA != head || commit.Commit.Committer.Date.IsZero() {
		return 0, ErrVerification
	}

	return commit.Commit.Committer.Date.Unix(), nil
}

// VerifyOwnerInventory rejects added, removed or changed owner packages.
func (d *ForgejoDriver) VerifyOwnerInventory(ctx context.Context, before PackageInventory) error {
	after, err := d.OwnerInventory(ctx)
	if err != nil {
		return err
	}
	// Report numeric identities only; package metadata can be private.
	var added, removed, changed []int64
	for id, original := range before {
		if current, ok := after[id]; !ok {
			removed = append(removed, id)
		} else if current != original {
			changed = append(changed, id)
		}
	}
	for id := range after {
		if _, ok := before[id]; !ok {
			added = append(added, id)
		}
	}
	if len(added)+len(removed)+len(changed) != 0 {
		slices.Sort(added)
		slices.Sort(removed)
		slices.Sort(changed)

		return fmt.Errorf("owner package IDs added=%v removed=%v changed=%v: %w", added, removed, changed, ErrVerification)
	}

	return nil
}

func (d *ForgejoDriver) verifyBranches(ctx context.Context, base string, want map[string]string) error {
	actual, err := d.branchHeads(ctx, base+"/branches")
	if err != nil {
		return err
	}
	if !maps.Equal(actual, want) {
		return fmt.Errorf("branch heads changed: %w", ErrVerification)
	}

	return nil
}

func (d *labDriver) verifyEmpty(ctx context.Context, endpoints ...string) error {
	for _, endpoint := range endpoints {
		var rows []struct{}
		if err := labGetJSON(ctx, d.client, endpoint, &rows); err != nil {
			return err
		}
		if rows == nil || len(rows) != 0 {
			return fmt.Errorf("expected empty %s: %w", endpoint, ErrVerification)
		}
	}

	return nil
}

func (d *ForgejoDriver) singleParent(ctx context.Context, base, head string) (string, error) {
	var commit struct {
		SHA     string
		Parents []struct{ SHA string }
	}
	if err := labGetJSON(ctx, d.client, base+"/git/commits/"+url.PathEscape(head), &commit); err != nil {
		return "", err
	}
	if commit.SHA != head || len(commit.Parents) != 1 || commit.Parents[0].SHA == "" {
		return "", ErrVerification
	}

	return commit.Parents[0].SHA, nil
}

func (p pull) unchangedSince(opened pull, trigger Trigger) bool {
	return p.Number == opened.Number && p.openAt(trigger) && p.Base == opened.Base
}

func (d *ForgejoDriver) verifyOpenPR(ctx context.Context, base string, trigger Trigger, opened *pull) (string, error) {
	if opened == nil || !opened.openAt(trigger) {
		return "", fmt.Errorf("missing matching PR creation receipt: %w", ErrVerification)
	}
	parent, err := d.singleParent(ctx, base, trigger.HeadSHA)
	if err != nil {
		return "", err
	}
	var pulls []pull
	if err := labGetJSON(ctx, d.client, base+"/pulls?state=all", &pulls); err != nil {
		return "", err
	}
	if len(pulls) != 1 || !pulls[0].unchangedSince(*opened, trigger) || opened.Base.SHA != parent {
		return "", fmt.Errorf("expected only open pull request #%d at pushed refs: %w", opened.Number, ErrVerification)
	}
	var pr pull
	if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/pulls/%d", base, opened.Number), &pr); err != nil {
		return "", err
	}
	if !pr.unchangedSince(*opened, trigger) {
		return "", fmt.Errorf("pull request #%d changed after creation: %w", opened.Number, ErrVerification)
	}

	return parent, nil
}
