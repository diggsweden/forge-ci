// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ForgejoDriver drives a disposable Forgejo endpoint from a forge-lab session.
type ForgejoDriver struct {
	labDriver
}

// ProvisionReleaseKeys installs only disposable signing material. Repository
// deletion retires the deploy key and the Actions secrets together.
func (d *ForgejoDriver) ProvisionReleaseKeys(ctx context.Context, repo Repo, bot *SSHSigner, encrypted, password string) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if repo.Owner != d.endpoint.Owner() || !strings.HasPrefix(repo.Name, d.session.RunPrefix()) {
		return ErrVerification
	}
	var current struct {
		ID    int64
		Path  string `json:"full_name"`
		Empty bool   `json:"empty"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo), &current); err != nil {
		return err
	}
	if current.ID != repo.ID || current.Path != repo.Owner+"/"+repo.Name || !current.Empty {
		return ErrVerification
	}

	return d.installReleaseKeys(ctx, repo, bot, encrypted, password)
}

// InstallVersionKey grants the disposable version job SSH push access.
func (d *ForgejoDriver) InstallVersionKey(ctx context.Context, repo Repo, public string) error {
	if repo.ID <= 0 || !strings.HasPrefix(repo.Name, DefaultNamespace) {
		return ErrVerification
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/keys", strings.TrimRight(d.endpoint.APIBaseURL, "/"), url.PathEscape(repo.Owner), url.PathEscape(repo.Name))
	key := struct {
		Title    string `json:"title"`
		Key      string `json:"key"`
		ReadOnly bool   `json:"read_only"`
	}{"version probe", public, false}

	return labSendJSON(ctx, d.client, http.MethodPost, endpoint, key)
}

// SingleJobLog requires a single successful runner task of the named run.
// The returned trace is for assertions only and may contain sensitive data.
func (d *ForgejoDriver) SingleJobLog(ctx context.Context, run RunResult, name string, labels ...string) (string, error) {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return "", err
	}
	if len(jobs) != 1 || !jobs[0].firstAttempt(run.ID) || jobs[0].Name != name || *jobs[0].Task <= 0 || jobs[0].Status != conclusionSuccess {
		return "", fmt.Errorf("expected one successful %s task: %w", name, ErrVerification)
	}
	if len(labels) > 0 && !jobs[0].ran(conclusionSuccess, labels) {
		return "", fmt.Errorf("unexpected %s runner route: %w", name, ErrVerification)
	}

	return d.jobLog(ctx, run.Repo, jobs[0])
}

// PlannedJobLog checks the two-task matrix probe before exposing its trace.
// The caller must never print the trace, even on failure.
func (d *ForgejoDriver) PlannedJobLog(ctx context.Context, run RunResult, labels []string) (string, error) {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return "", err
	}
	if len(jobs) != 2 {
		return "", ErrVerification
	}
	for _, job := range jobs {
		if !job.firstAttempt(run.ID) || !job.ran(conclusionSuccess, labels) {
			return "", ErrVerification
		}
	}
	const planner = "plan"
	if jobs[1].Name == planner {
		jobs[0], jobs[1] = jobs[1], jobs[0]
	}
	if jobs[0].Name != planner || jobs[1].Name == planner {
		return "", ErrVerification
	}

	return d.jobLog(ctx, run.Repo, jobs[1])
}

// TagCommit reads the peeled commit independently of the Go module cache.
func (d *ForgejoDriver) TagCommit(ctx context.Context, repo Repo, tag string) (string, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/tags/%s", strings.TrimRight(d.endpoint.APIBaseURL, "/"), url.PathEscape(repo.Owner), url.PathEscape(repo.Name), url.PathEscape(tag))
	var result struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := labGetJSON(ctx, d.client, endpoint, &result); err != nil {
		return "", err
	}
	if result.Name != tag || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(result.Commit.SHA) {
		return "", ErrVerification
	}

	return result.Commit.SHA, nil
}

// SetActions keeps seed pushes separate from the event under test.
func (d *ForgejoDriver) SetActions(ctx context.Context, repo Repo, enabled bool) error {
	return labSendJSON(ctx, d.client, http.MethodPatch, d.repoURL(repo), map[string]bool{"has_actions": enabled})
}

// ConfigureAuth sets Actions secrets and variables on the Forgejo repository.
func (d *ForgejoDriver) ConfigureAuth(ctx context.Context, repo Repo, secrets, vars map[string]string) error {
	base := fmt.Sprintf("%s/repos/%s/%s/actions", strings.TrimRight(d.endpoint.APIBaseURL, "/"), url.PathEscape(repo.Owner), url.PathEscape(repo.Name))

	for k, v := range secrets {
		if err := labSendJSON(ctx, d.client, http.MethodPut, base+"/secrets/"+url.PathEscape(k), map[string]string{"data": v}); err != nil {
			return fmt.Errorf("set forgejo secret %s: %w", k, err)
		}
	}

	for k, v := range vars {
		if err := labSendJSON(ctx, d.client, http.MethodPost, base+"/variables/"+url.PathEscape(k), map[string]string{fieldValue: v}); err != nil {
			return fmt.Errorf("set forgejo variable %s: %w", k, err)
		}
	}

	return nil
}

// PushTree pushes the fixture directory to the scratch repository and triggers
// a branch push, pull request, or tag event.
func (d *ForgejoDriver) PushTree(ctx context.Context, repo Repo, dir string, trigger Trigger) (string, error) {
	if trigger.Kind == TriggerPR {
		trigger = bindForgejoPR(repo, trigger)
	}

	return pushWithTrigger(ctx, repo, dir, trigger, d.git, func(ctx context.Context, pr pushedPR) error {
		return d.openPR(ctx, repo, pr)
	})
}

const forgejoDispatch = "workflow_dispatch"
const forgejoCancelled = "cancelled"

// DispatchDevelopment sends one request on main only after both pushed heads
// are visible. The workflow itself resolves the separate source branch.
func (d *ForgejoDriver) DispatchDevelopment(ctx context.Context, repo Repo, main, branch, head string) (RunResult, error) {
	base := d.repoURL(repo)
	pr := pushedPR{base: defaultBranch, baseSHA: main, head: branch, headSHA: head}
	if err := d.waitForBranches(ctx, base+"/branches", pr); err != nil {
		return RunResult{}, err
	}
	const workflow = "development.yml"
	request := struct {
		Ref string `json:"ref"`
	}{defaultBranch}
	if err := labSendJSON(ctx, d.client, http.MethodPost, base+"/actions/workflows/"+workflow+"/dispatches", request); err != nil {
		return RunResult{}, err
	}
	run, err := d.WaitForRun(ctx, repo, Trigger{Kind: forgejoDispatch, Workflow: workflow, HeadSHA: main, Timeout: 30 * time.Minute})
	run.Repo, run.HeadSHA = repo, main

	return run, err
}

// WaitForRun polls Forgejo Actions runs for repo until one completes or times out.
func (d *ForgejoDriver) WaitForRun(ctx context.Context, repo Repo, trigger Trigger) (RunResult, error) {
	if trigger.Workflow == "" || trigger.HeadSHA == "" {
		return RunResult{}, fmt.Errorf("forgejo workflow and commit required: %w", ErrMissingInput)
	}
	timeout := trigger.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}

	deadline := time.Now().Add(timeout)
	runsURL := fmt.Sprintf("%s/repos/%s/%s/actions/runs", strings.TrimRight(d.endpoint.APIBaseURL, "/"), url.PathEscape(repo.Owner), url.PathEscape(repo.Name))

	for time.Now().Before(deadline) {
		run, done, err := d.pollLatestRun(ctx, runsURL, trigger)
		if err != nil {
			return RunResult{}, err
		}

		if done {
			// ConsumerJobs collects narrower diagnostics after validating the route.
			if !trigger.externalConsumer {
				d.addFailedJobLogs(ctx, repo, trigger.Workflow, &run)
			}

			return run, nil
		}

		select {
		case <-ctx.Done():
			return RunResult{}, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}

	return RunResult{}, fmt.Errorf("forgejo run on %s/%s: %w", repo.Owner, repo.Name, ErrTimeout)
}

// VerifyOnlyRelease also catches publication under an unrelated tag.
func (d *ForgejoDriver) VerifyOnlyRelease(ctx context.Context, repo Repo, tag string) error {
	var releases []struct {
		Tag string `json:"tag_name"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/releases", &releases); err != nil {
		return err
	}
	if len(releases) != 1 || releases[0].Tag != tag {
		return fmt.Errorf("expected exactly one release at %s: %w", tag, ErrVerification)
	}

	return nil
}

// FetchRelease fetches a published release and its assets by tag.
func (d *ForgejoDriver) FetchRelease(ctx context.Context, repo Repo, tag string) (Release, error) {
	if err := d.checkReleaseLookup(repo, tag); err != nil {
		return Release{}, err
	}
	project := d.repoURL(repo)
	endpoint := project + "/releases/tags/" + url.PathEscape(tag)

	var payload struct {
		ID         int64  `json:"id"`
		TagName    string `json:"tag_name"`
		Name       string `json:"name"`
		HTMLURL    string `json:"html_url"`
		Body       string `json:"body"`
		Draft      *bool  `json:"draft"`
		Prerelease *bool  `json:"prerelease"`
		Assets     []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			DownloadURL string `json:"browser_download_url"`
			Size        int64  `json:"size"`
		} `json:"assets"`
	}

	if err := d.releaseJSON(ctx, endpoint, &payload); err != nil {
		if errors.Is(err, errNotFound) {
			return Release{}, ErrReleaseNotFound
		}

		return Release{}, fmt.Errorf("fetch forgejo release %s: %w", tag, err)
	}

	private, err := d.privateRelease(ctx, repo, project, tag, payload.TagName)
	if err != nil {
		return Release{}, err
	}
	assets := make([]ReleaseAsset, 0, len(payload.Assets))
	for _, a := range payload.Assets {
		asset := ReleaseAsset{Name: a.Name, DownloadURL: a.DownloadURL, Size: a.Size}
		if private {
			if err := d.bindForgejoAsset(repo, tag, payload.ID, a.ID, &asset); err != nil {
				return Release{}, err
			}
		}
		assets = append(assets, asset)
	}

	return Release{TagName: payload.TagName, Name: payload.Name, HTMLURL: payload.HTMLURL, Assets: assets,
		Body: payload.Body, Draft: payload.Draft, Prerelease: payload.Prerelease}, nil
}

// VerifyOnlyRun also rejects a workflow unexpectedly triggered on the seed branch.
func (d *ForgejoDriver) VerifyOnlyRun(ctx context.Context, run RunResult) error {
	var listed struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(run.Repo)+"/actions/runs", &listed); err != nil {
		return err
	}
	if len(listed.Runs) != 1 || strconv.FormatInt(listed.Runs[0].ID, 10) != run.ID || listed.Runs[0].CommitSHA != run.HeadSHA {
		return fmt.Errorf("expected only run %s at %s: %w", run.ID, run.HeadSHA, ErrVerification)
	}

	return nil
}

func (d *ForgejoDriver) installReleaseKeys(ctx context.Context, repo Repo, bot *SSHSigner, encrypted, password string) error {
	if err := d.InstallVersionKey(ctx, repo, bot.PublicKeyLine); err != nil {
		return err
	}

	return d.ConfigureAuth(ctx, repo, map[string]string{
		releaseSSHSigningKey:         bot.PrivateKeyPEM,
		"RELEASE_COSIGN_PRIVATE_KEY": encrypted,
		"RELEASE_COSIGN_PASSPHRASE":  password,
	}, nil)
}

func (d *ForgejoDriver) openPR(ctx context.Context, repo Repo, pr pushedPR) error {
	base := d.repoURL(repo)
	if err := d.waitForBranches(ctx, base+"/branches", pr); err != nil {
		return err
	}
	var opened pull
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, base+"/pulls", map[string]string{
		fieldTitle: "e2e pull request",
		"head":     pr.head,
		"base":     pr.base,
	}, &opened); err != nil {
		return err
	}
	if !opened.openAt(Trigger{Branch: pr.head, HeadSHA: pr.headSHA, BaseBranch: pr.base}) || opened.Base.SHA != pr.baseSHA {
		return fmt.Errorf("expected an open, unmerged PR matching pushed branches: %w", ErrVerification)
	}
	if repo.openedPR != nil {
		*repo.openedPR = opened
	}

	return nil
}

type workflowRun struct {
	ID           int64  `json:"id"`
	CommitSHA    string `json:"commit_sha"`
	Workflow     string `json:"workflow_id"`
	Event        string `json:"event"`
	TriggerEvent string `json:"trigger_event"`
	Status       string `json:"status"`
	HTMLURL      string `json:"html_url"`
}

func (run workflowRun) matches(trigger Trigger) bool {
	event := trigger.actionsEvent()

	// Forgejo can omit event for manual dispatches. The authoritative
	// trigger_event is still required, and a conflicting event never matches.
	return run.CommitSHA == trigger.HeadSHA && run.Workflow == trigger.Workflow && run.TriggerEvent == event &&
		(run.Event == event || event == forgejoDispatch && run.Event == "")
}

func (d *ForgejoDriver) pollLatestRun(ctx context.Context, runsURL string, trigger Trigger) (RunResult, bool, error) {
	var payload struct {
		WorkflowRuns []workflowRun `json:"workflow_runs"`
	}

	if err := labGetJSON(ctx, d.client, runsURL, &payload); err != nil {
		return RunResult{}, false, err
	}

	var latest workflowRun
	for _, run := range payload.WorkflowRuns {
		if !run.matches(trigger) {
			continue
		}
		if run.ID <= 0 || latest.ID != 0 {
			return RunResult{}, false, fmt.Errorf("invalid or ambiguous run for %s at %s: %w", trigger.Workflow, trigger.HeadSHA, ErrVerification)
		}
		latest = run
	}
	if !forgejoTerminal(latest.Status) {
		return RunResult{}, false, nil
	}

	return RunResult{
		ID:         strconv.FormatInt(latest.ID, 10),
		Status:     latest.Status,
		Conclusion: latest.Status,
		WebURL:     latest.HTMLURL,
	}, true, nil
}

const forgejoRunning = "running"

func forgejoTerminal(status string) bool {
	switch status {
	case conclusionSuccess, conclusionFailure, forgejoCancelled, jobSkipped, "error":
		return true
	default:
		return false
	}
}

func (d *ForgejoDriver) repoURL(repo Repo) string {
	return fmt.Sprintf("%s/repos/%s/%s", strings.TrimRight(d.endpoint.APIBaseURL, "/"), url.PathEscape(repo.Owner), url.PathEscape(repo.Name))
}

func (d *ForgejoDriver) runJobs(ctx context.Context, repo Repo, runID string) ([]forgeJob, error) {
	var jobs []forgeJob
	err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/actions/runs/"+url.PathEscape(runID)+"/jobs", &jobs)

	return jobs, err
}

func (d *ForgejoDriver) jobLog(ctx context.Context, repo Repo, job forgeJob) (string, error) {
	address := fmt.Sprintf("%s/actions/jobs/%d/logs?attempt=%d", d.repoURL(repo), job.ID, job.Attempt)

	return labGetText(ctx, d.client, address, 8<<20)
}

func (d *ForgejoDriver) addFailedJobLogs(ctx context.Context, repo Repo, workflow string, run *RunResult) {
	if run.Succeeded() {
		return
	}
	jobs, err := d.runJobs(ctx, repo, run.ID)
	if err != nil {
		return
	}

	var logs failedJobLogs
	for _, job := range jobs {
		// Reusable workflow callers have no task log.
		if job.Status != conclusionFailure || job.Attempt <= 0 || job.Task != nil && *job.Task == 0 {
			continue
		}
		d.addFailedJob(ctx, repo, workflow, run.ID, job, &logs)
	}

	logs.attach(run)
}

func (d *ForgejoDriver) addFailedJob(ctx context.Context, repo Repo, workflow, runID string, job forgeJob, logs *failedJobLogs) {
	if workflow == "runtime.yml" && runtimeSmokeJob.MatchString(job.Name) {
		if job.firstAttempt(runID) && *job.Task > 0 {
			marker := d.failureMarker(ctx, repo, job, runtimeSmokeStep, runtimeSmokeTrace)
			fmt.Fprintf(&logs.markers, "job %d: runtime smoke: %s\n", job.ID, marker)
		}

		return
	}
	if body, err := d.jobLog(ctx, repo, job); err == nil {
		logs.add(job.ID, job.Name, job.Status, body)
	} else {
		logs.add(job.ID, job.Name, job.Status, "")
	}
}
