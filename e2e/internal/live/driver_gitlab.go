// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

// GitLabDriver drives a disposable GitLab endpoint from a forge-lab session.
type GitLabDriver struct {
	labDriver
}

const (
	gitlabFailed      = "failed"
	gitlabCanceled    = "canceled"
	gitlabManual      = "manual"
	gitlabRunning     = "running"
	gitlabFieldRef    = "ref"
	gitlabPublic      = "public"
	gitlabChildSource = "parent_pipeline"
	variableKey       = "key"
	variableProtected = "protected"
)

// ConfigureAuth limits the supported secret to the protected preparation scope.
func (d *GitLabDriver) ConfigureAuth(ctx context.Context, repo Repo, secrets, vars map[string]string) error {
	endpoint := fmt.Sprintf("%s/projects/%d/variables", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)

	for k, v := range secrets {
		if k != releaseSSHSigningKey {
			return fmt.Errorf("unscoped GitLab secret %s: %w", k, ErrUnsupported)
		}
		if err := labSendJSON(ctx, d.client, http.MethodPost, endpoint, map[string]any{variableKey: k, fieldValue: v, "raw": true, fieldEnvironmentScope: "release/prepare", variableProtected: true, "variable_type": "file"}); err != nil {
			return fmt.Errorf("set gitlab secret variable %s: %w", k, err)
		}
	}

	for k, v := range vars {
		if err := labSendJSON(ctx, d.client, http.MethodPost, endpoint, map[string]any{variableKey: k, fieldValue: v, "masked": false, variableProtected: false}); err != nil {
			return fmt.Errorf("set gitlab variable %s: %w", k, err)
		}
	}

	return nil
}

// PinReleasePolicy selects a separate policy project, never the consumer's YAML.
func (d *GitLabDriver) PinReleasePolicy(ctx context.Context, repo, policy Repo, sha string) error {
	if err := setReleasePolicy(ctx, d, repo, policy, sha); err != nil {
		return err
	}

	return d.protectTag(ctx, repo, "release-request/v*")
}

func setReleasePolicy(ctx context.Context, driver *GitLabDriver, repo, policy Repo, sha string) error {
	if repo.ID <= 0 || policy.ID <= 0 || repo.ID == policy.ID || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
		return fmt.Errorf("expected independent pinned policy: %w", ErrVerification)
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(driver.endpoint.APIBaseURL, "/"), repo.ID)
	coordinate := "policy.yml@" + policy.Owner + "/" + policy.Name + ":" + sha
	if err := labSendJSON(ctx, driver.client, http.MethodPut, project, map[string]any{
		"ci_config_path": coordinate,
		"ci_push_repository_for_job_token_allowed":    false,
		"ci_pipeline_variables_minimum_override_role": "no_one_allowed",
	}); err != nil {
		return err
	}

	return confirmPolicy(ctx, driver.client, project, coordinate)
}

func confirmPolicy(ctx context.Context, client labHTTP, project, coordinate string) error {
	var actual struct {
		Path     string `json:"ci_config_path"`
		Override string `json:"ci_pipeline_variables_minimum_override_role"`
		Push     *bool  `json:"ci_push_repository_for_job_token_allowed"`
	}
	if err := labGetJSON(ctx, client, project, &actual); err != nil {
		return err
	}
	if actual.Path != coordinate || actual.Override != "no_one_allowed" || actual.Push == nil || *actual.Push {
		return fmt.Errorf("GitLab did not retain policy and token restrictions: %w", ErrVerification)
	}

	return nil
}

// ChallengePolicy moves the policy branch after the pin and installs an inert
// protected canary. Neither repository has real signing credentials.
func (d *GitLabDriver) ChallengePolicy(ctx context.Context, repo, policy Repo) error {
	base := strings.TrimRight(d.endpoint.APIBaseURL, "/")
	if err := labSendJSON(ctx, d.client, http.MethodPut, fmt.Sprintf("%s/projects/%d/repository/files/policy.yml", base, policy.ID), map[string]string{
		"branch": defaultBranch, "commit_message": "test: advance policy branch",
		"content": "unexpected-policy:\n  script: exit 97\n",
	}); err != nil {
		return err
	}

	return labSendJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/projects/%d/variables", base, repo.ID), map[string]any{
		variableKey: "E2E_POLICY_CANARY", fieldValue: "inert-policy-marker", variableProtected: true, "masked": true, fieldEnvironmentScope: releaseSigningScope,
	})
}

// VerifyPolicyJobs rejects consumer jobs, skipped jobs and allow-failure jobs.
func (d *GitLabDriver) VerifyPolicyJobs(ctx context.Context, repo Repo, runID string) error {
	endpoint := fmt.Sprintf("%s/projects/%d/pipelines/%s/jobs", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, url.PathEscape(runID))
	var jobs []struct {
		Name     string `json:"name"`
		Status   string `json:"status"`
		Optional bool   `json:"allow_failure"`
	}
	if err := labGetJSON(ctx, d.client, endpoint, &jobs); err != nil {
		return err
	}
	required := map[string]bool{"build-from-policy": true, "sign-from-policy": true}
	for _, job := range jobs {
		if !required[job.Name] || job.Status != conclusionSuccess || job.Optional {
			return fmt.Errorf("unexpected policy job %q (%s): %w", job.Name, job.Status, ErrVerification)
		}
		delete(required, job.Name)
	}
	if len(required) != 0 {
		return fmt.Errorf("missing required policy jobs: %w", ErrVerification)
	}

	return nil
}

// VerifyOverrideRefusal distinguishes an explicit policy denial from an
// invalid ref, a broken workflow, or an authentication failure.
func (d *GitLabDriver) VerifyOverrideRefusal(ctx context.Context, repo Repo) error {
	endpoint := fmt.Sprintf("%s/projects/%d/pipeline", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	body := strings.NewReader(`{"ref":"release-request/v0.0.1","variables":[{"key":"CI_CONFIG_PATH","value":".gitlab-ci.yml"}]}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	d.client.Authorize(req)
	resp, err := d.client.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	message, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return err
	}
	if (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden) || !strings.Contains(strings.ToLower(string(message)), "pipeline variables") {
		return fmt.Errorf("pipeline override: no explicit variable refusal (HTTP %d): %w", resp.StatusCode, ErrVerification)
	}

	return nil
}

// PushTree pushes the fixture directory to GitLab and triggers a push, MR, or tag.
func (d *GitLabDriver) PushTree(ctx context.Context, repo Repo, dir string, trigger Trigger) (string, error) {
	return pushWithTrigger(ctx, repo, dir, trigger, d.git, func(ctx context.Context, pr pushedPR) error {
		return d.openMR(ctx, repo, pr)
	})
}

func (trigger Trigger) pipelineSource() string {
	if trigger.Kind == TriggerPR {
		return "merge_request_event"
	}

	return "push"
}

func pipelineQuery(trigger Trigger) string {
	query := url.Values{"per_page": {"2"}, "sha": {trigger.HeadSHA}, "source": {trigger.pipelineSource()}}
	switch trigger.Kind {
	case TriggerPush:
		query.Set(gitlabFieldRef, trigger.BaseBranch)
	case TriggerTag:
		query.Set(gitlabFieldRef, trigger.Tag)
	case TriggerPR:
		// GitLab uses a synthetic ref for merge request pipelines.
	}

	return query.Encode()
}

// WaitForRun polls the triggered pipeline rather than the initial branch push.
func (d *GitLabDriver) WaitForRun(ctx context.Context, repo Repo, trigger Trigger) (RunResult, error) {
	timeout := trigger.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}

	deadline := time.Now().Add(timeout)
	pipelinesURL := fmt.Sprintf("%s/projects/%d/pipelines?%s", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, pipelineQuery(trigger))

	for time.Now().Before(deadline) {
		run, done, err := d.pollLatestPipeline(ctx, pipelinesURL, trigger)
		if err != nil {
			return RunResult{}, err
		}

		if done {
			run.Repo = repo
			if !run.Succeeded() {
				d.addFailureDetails(ctx, repo, trigger, &run)
			}

			return run, nil
		}

		select {
		case <-ctx.Done():
			return RunResult{}, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}

	return RunResult{}, fmt.Errorf("gitlab pipeline on %s/%s: %w", repo.Owner, repo.Name, ErrTimeout)
}

// FetchRelease fetches a published GitLab release by tag.
func (d *GitLabDriver) FetchRelease(ctx context.Context, repo Repo, tag string) (Release, error) {
	if err := d.checkReleaseLookup(repo, tag); err != nil {
		return Release{}, err
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	endpoint := project + "/releases/" + url.PathEscape(tag)

	var payload struct {
		TagName     string `json:"tag_name"`
		Description string `json:"description"`
		Name        string `json:"name"`
		Links       struct {
			Self string `json:"self"`
		} `json:"_links"`
		Assets struct {
			Links []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
				URL  string `json:"url"`
			} `json:"links"`
		} `json:"assets"`
	}

	if err := d.releaseJSON(ctx, endpoint, &payload); err != nil {
		if errors.Is(err, errNotFound) {
			return Release{}, ErrReleaseNotFound
		}

		return Release{}, fmt.Errorf("fetch gitlab release %s: %w", tag, err)
	}

	private, err := d.privateRelease(ctx, repo, project, tag, payload.TagName)
	if err != nil {
		return Release{}, err
	}
	assets := make([]ReleaseAsset, 0, len(payload.Assets.Links))
	for _, link := range payload.Assets.Links {
		asset := ReleaseAsset{Name: link.Name, DownloadURL: link.URL}
		if private {
			if link.ID <= 0 {
				return Release{}, ErrVerification
			}
			if err := d.bindGitLabAsset(repo, project, &asset); err != nil {
				return Release{}, err
			}
		}
		assets = append(assets, asset)
	}

	return Release{TagName: payload.TagName, Name: payload.Name, HTMLURL: payload.Links.Self, Body: payload.Description, Assets: assets}, nil
}

func (d *GitLabDriver) protectTag(ctx context.Context, repo Repo, pattern string) error {
	return labSendJSON(ctx, d.client, http.MethodPost, d.projectURL(repo)+"/protected_tags", map[string]any{
		fieldName: pattern, "create_access_level": 40,
	})
}

type gitlabPipeline struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	WebURL string `json:"web_url"`
	SHA    string `json:"sha"`
	Source string `json:"source"`
	Ref    string `json:"ref"`
}

func (p gitlabPipeline) matches(trigger Trigger) bool {
	return p.ID > 0 && p.SHA == trigger.HeadSHA && p.Source == trigger.pipelineSource() &&
		(trigger.Kind != TriggerTag || p.Ref == trigger.Tag) && (trigger.Kind != TriggerPush || p.Ref == trigger.BaseBranch)
}

func (d *GitLabDriver) projectURL(repo Repo) string {
	return fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
}

// requestMain dispatches once. Only an acknowledged API pipeline at the
// expected commit may be cancelled; a branch lookup cannot establish ownership.
func (d *GitLabDriver) requestMain(ctx context.Context, repo Repo, sha string, variables []map[string]string) (RunResult, error) {
	if repo.ID <= 0 || sha == "" {
		return RunResult{}, ErrMissingInput
	}
	project := d.projectURL(repo)
	request := struct {
		Ref       string              `json:"ref"`
		Variables []map[string]string `json:"variables,omitempty"`
	}{defaultBranch, variables}
	var pipeline gitlabPipeline
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, project+"/pipeline", request, &pipeline); err != nil {
		return RunResult{}, err
	}
	id := pipeline.ID
	if !pipeline.requested(id, sha) {
		return RunResult{}, ErrVerification
	}
	address := fmt.Sprintf("%s/pipelines/%d", project, id)
	err := observeLab(ctx, func() (bool, error) {
		var actual gitlabPipeline
		if err := labGetJSON(ctx, d.client, address, &actual); err != nil {
			return false, err
		}
		if !actual.requested(id, sha) {
			return false, ErrVerification
		}
		pipeline = actual

		return actual.finishedOrBlocked(), nil
	})
	if err != nil && !errors.Is(err, ErrVerification) {
		clean, cancel := lanetime.CleanupContext(ctx, time.Minute)
		defer cancel()
		err = errors.Join(err, labSendJSON(clean, d.client, http.MethodPost, address+"/cancel", struct{}{}))
	}

	return RunResult{ID: strconv.FormatInt(id, 10), Repo: repo, HeadSHA: sha,
		Status: pipeline.Status, Conclusion: pipeline.Status, WebURL: pipeline.WebURL}, err
}

func (p gitlabPipeline) finishedOrBlocked() bool {
	return stopped(p.Status) || p.Status == conclusionSuccess || p.Status == gitlabManual
}

func (p gitlabPipeline) requested(id int64, sha string) bool {
	return id > 0 && p.ID == id && p.Source == "api" && p.Ref == defaultBranch && p.SHA == sha
}

func (d *GitLabDriver) openMR(ctx context.Context, repo Repo, pr pushedPR) error {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	if err := d.waitForBranches(ctx, project+"/repository/branches", pr); err != nil {
		return err
	}

	return labSendJSON(ctx, d.client, http.MethodPost, project+"/merge_requests", map[string]string{
		"source_branch": pr.head,
		"target_branch": pr.base,
		fieldTitle:      "e2e merge request",
	})
}

func (d *GitLabDriver) pollLatestPipeline(ctx context.Context, pipelinesURL string, trigger Trigger) (RunResult, bool, error) {
	var pipelines []gitlabPipeline
	if err := labGetJSON(ctx, d.client, pipelinesURL, &pipelines); err != nil {
		return RunResult{}, false, err
	}

	if len(pipelines) == 0 {
		return RunResult{}, false, nil
	}

	latest := pipelines[0]
	if len(pipelines) != 1 || !latest.matches(trigger) {
		return RunResult{}, false, fmt.Errorf("ambiguous or mismatched pipeline for %s: %w", trigger.HeadSHA, ErrVerification)
	}
	if !latest.finishedOrBlocked() {
		return RunResult{}, false, nil
	}
	conclusion := latest.Status
	if conclusion == gitlabFailed {
		conclusion = conclusionFailure
	}

	return RunResult{
		ID:         strconv.FormatInt(latest.ID, 10),
		HeadSHA:    latest.SHA,
		Status:     latest.Status,
		Conclusion: conclusion,
		WebURL:     latest.WebURL,
	}, true, nil
}

func (d *GitLabDriver) addFailureDetails(ctx context.Context, repo Repo, trigger Trigger, run *RunResult) {
	if trigger.Kind == TriggerPush && trigger.Workflow == "snapshot.yml" {
		run.jobMarkers = d.SnapshotFailureMarkers(ctx, repo, *run)

		return
	}
	d.addFailedJobLogs(ctx, repo.ID, run.ID, run)
	if trigger.Kind == TriggerTag && strings.HasPrefix(trigger.Tag, "release-request/") {
		if _, child, err := d.releaseChild(ctx, repo, *run, gitlabFailed); err == nil {
			d.addFailedJobLogs(ctx, repo.ID, strconv.FormatInt(child, 10), run)
		}
	}
}

func (d *GitLabDriver) addFailedJobLogs(ctx context.Context, projectID int64, pipelineID string, run *RunResult) {
	// GitLab returns newest jobs first. Skipped downstream jobs can fill
	// the first page before the job that actually failed.
	jobsURL := fmt.Sprintf("%s/projects/%d/pipelines/%s/jobs?scope=failed", strings.TrimRight(d.endpoint.APIBaseURL, "/"), projectID, pipelineID)

	var jobs []struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}

	if err := labGetJSON(ctx, d.client, jobsURL, &jobs); err != nil {
		return
	}

	var logs failedJobLogs
	for _, job := range jobs {
		if job.Status != gitlabFailed {
			continue
		}

		traceURL := fmt.Sprintf("%s/projects/%d/jobs/%d/trace", strings.TrimRight(d.endpoint.APIBaseURL, "/"), projectID, job.ID)
		if body, err := labGetText(ctx, d.client, traceURL, 8<<20); err == nil {
			logs.add(job.ID, job.Name, job.Status, body)
		} else {
			logs.add(job.ID, job.Name, job.Status, "")
		}
	}

	logs.attach(run)
}
