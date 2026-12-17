// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OpenConsumerPR keeps Actions off for both pushes, including any sibling
// release workflow. The only configured inputs are ordinary runner variables.
func (d *ForgejoDriver) OpenConsumerPR(ctx context.Context, repo Repo, consumer ExternalConsumer, layer PublishedLayer, image string) error {
	if err := d.SetActions(ctx, repo, false); err != nil {
		return err
	}
	pr, err := consumer.push(ctx, &d.labDriver, repo)
	if err != nil {
		return err
	}
	if err = d.waitSelfBuildRepo(ctx, repo); err != nil {
		return err
	}
	if err = d.SetActions(ctx, repo, true); err != nil {
		return err
	}
	vars := map[string]string{"CI_RUNNER_LABEL": marshalStringSlice(layer.RunnerTags)}
	if image != "" {
		vars["CI_JOB_IMAGE"] = image
	}
	if err = d.ConfigureAuth(ctx, repo, nil, vars); err != nil {
		return err
	}

	return d.openPR(ctx, repo, pr)
}

// ConsumerJobs returns first-attempt jobs executed on the expected runners
// and attaches only scoped failure markers to the run.
func (d *ForgejoDriver) ConsumerJobs(ctx context.Context, repo Repo, run *RunResult, labels []string) ([]SelfBuildJob, error) {
	jobs, err := d.runJobs(ctx, repo, run.ID)
	if err != nil {
		return nil, err
	}
	var executed []SelfBuildJob
	for _, job := range jobs {
		if !job.firstAttempt(run.ID) {
			return nil, ErrVerification
		}
		if job.Status == jobSkipped && job.withheld() {
			continue
		}
		if !job.ran(job.Status, labels) {
			return nil, ErrVerification
		}
		if job.Status == conclusionFailure {
			marker := d.failureMarker(ctx, repo, job, consumerStep, consumerTrace)
			run.jobMarkers += fmt.Sprintf("job %d: %s\n", job.ID, marker)
		}
		executed = append(executed, SelfBuildJob{ID: job.ID, Name: job.Name, Status: job.Status})
	}

	return executed, nil
}

func consumerStep(name string) string {
	switch name {
	case "Checkout repository":
		return "checkout/bootstrap"
	case "Lint project documentation":
		return "documentation lint"
	default:
		return ""
	}
}

func consumerTrace(body string) string {
	return forgejoTraceMarker(body, consumerFailureLine)
}

func consumerFailureLine(line string) string {
	switch {
	case line == "✗ Markdown linting failed":
		return "nanolinter markdown failed"
	case strings.HasPrefix(line, "Error: probe base branch: "),
		strings.HasPrefix(line, "Error: fetch base branch: "):
		return "checkout failed"
	case strings.HasPrefix(line, "ERROR: cannot download the forge-ci binary (curl exit "),
		strings.HasPrefix(line, "ERROR: the downloaded forge-ci binary is not the one the pinned commit records: "),
		strings.HasPrefix(line, "ERROR: curl and sha256sum are needed to download the forge-ci binary: "):
		return "forge-ci bootstrap failed"
	default:
		return ""
	}
}

// ConsumerCanaryName and ConsumerCanaryValue probe signer isolation without a real key.
const (
	ConsumerCanaryName  = "RELEASE_COSIGN_PRIVATE_KEY"
	ConsumerCanaryValue = "inert-signer-scope-canary"
)

// OpenConsumerMR requires a successful pipeline before merging the staged branches.
func (d *GitLabDriver) OpenConsumerMR(ctx context.Context, repo Repo, consumer ExternalConsumer, canary bool) (int64, error) {
	project := d.projectURL(repo)
	if err := d.requireConsumerPipeline(ctx, project); err != nil {
		return 0, err
	}
	if canary {
		if err := d.ConfigureAuth(ctx, repo, nil, map[string]string{ConsumerCanaryName: ConsumerCanaryValue}); err != nil {
			return 0, err
		}
	}
	pr, err := consumer.push(ctx, &d.labDriver, repo)
	if err != nil {
		return 0, err
	}

	return d.waitConsumerMR(ctx, project, pr)
}

func (d *GitLabDriver) requireConsumerPipeline(ctx context.Context, project string) error {
	return labSendJSON(ctx, d.client, http.MethodPut, project, map[string]bool{
		"only_allow_merge_if_pipeline_succeeds": true, "allow_merge_on_skipped_pipeline": false,
	})
}

func (d *GitLabDriver) waitConsumerMR(ctx context.Context, project string, pr pushedPR) (int64, error) {
	if err := d.waitForBranches(ctx, project+"/repository/branches", pr); err != nil {
		return 0, err
	}
	trigger := Trigger{Kind: TriggerPR, BaseBranch: pr.base, Branch: pr.head, HeadSHA: pr.headSHA}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var iid int64
	err := observeLab(ctx, func() (bool, error) {
		var requests []mergeRequest
		if err := labGetJSON(ctx, d.client, project+"/merge_requests?per_page=2", &requests); err != nil {
			return false, err
		}
		if len(requests) == 0 {
			return false, nil
		}
		if len(requests) != 1 || !requests[0].openedAt(trigger) {
			return false, fmt.Errorf("expected one open consumer MR at %s: %w", trigger.HeadSHA, ErrVerification)
		}
		iid = requests[0].IID

		return true, nil
	})

	return iid, err
}

// ConsumerMRStatus ties mergeability to this MR's current pipeline, not just
// another pipeline on the branch or a stale result from before the rerun.
func (d *GitLabDriver) ConsumerMRStatus(ctx context.Context, repo Repo, iid int64, trigger Trigger, run RunResult) (string, error) {
	project := d.projectURL(repo)
	if err := d.verifyConsumerMergeGate(ctx, project); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var status string
	err := observeLab(ctx, func() (bool, error) {
		var current struct {
			mergeRequest
			Pipeline gitlabPipeline `json:"head_pipeline"`
		}
		if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/merge_requests/%d", project, iid), &current); err != nil {
			return false, err
		}
		if current.IID != iid || !current.openedAt(trigger) {
			return false, ErrVerification
		}
		p := current.Pipeline
		status = current.Status

		return strconv.FormatInt(p.ID, 10) == run.ID && p.SHA == trigger.HeadSHA && p.Status == run.Status &&
			!slices.Contains([]string{"checking", "unchecked", "preparing", "ci_still_running", ""}, status), nil
	})

	return status, err
}

func (d *GitLabDriver) verifyConsumerMergeGate(ctx context.Context, project string) error {
	var settings struct {
		Required bool  `json:"only_allow_merge_if_pipeline_succeeds"`
		Skipped  *bool `json:"allow_merge_on_skipped_pipeline"`
	}
	if err := labGetJSON(ctx, d.client, project, &settings); err != nil {
		return err
	}
	if !settings.Required || settings.Skipped == nil || *settings.Skipped {
		return ErrVerification
	}

	return nil
}

// VerifyConsumerCanary checks every dispatched job, including successful
// siblings. Best-effort failure diagnostics cannot establish non-disclosure.
func (d *GitLabDriver) VerifyConsumerCanary(ctx context.Context, run RunResult, checks, tags []string) error {
	if run.Status != gitlabFailed || len(checks) == 0 {
		return ErrVerification
	}
	project := d.projectURL(run.Repo)
	jobs, err := d.indexedPipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return err
	}
	labels := slices.Sorted(slices.Values(tags))
	for _, name := range checks {
		job := jobs[name]
		if job.Status != gitlabFailed || job.Optional || !job.assignedTo(labels) {
			return fmt.Errorf("expected a required failed consumer check %s: %w", name, ErrVerification)
		}
	}
	for _, job := range jobs {
		if err := d.verifyCanaryTrace(ctx, project, job, slices.Contains(checks, job.Name)); err != nil {
			return err
		}
	}

	return nil
}

func (d *GitLabDriver) verifyCanaryTrace(ctx context.Context, project string, job handoffJob, check bool) error {
	if job.Runner.ID == 0 && (job.Status == jobSkipped || job.Status == gitlabManual) {
		return nil
	}
	trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, job.ID), 8<<20)
	if err != nil {
		return err
	}
	if strings.TrimSpace(trace) == "" || strings.Contains(trace, ConsumerCanaryValue) {
		return fmt.Errorf("cannot confirm canary non-disclosure in job %d: %w", job.ID, ErrVerification)
	}
	if check && !strings.Contains(trace, ConsumerCanaryName+" must not be available to a source-check job") {
		return fmt.Errorf("missing canary refusal in check job %d: %w", job.ID, ErrVerification)
	}

	return nil
}

// ScopeConsumerCanary reruns the same MR, so discovery by SHA alone would
// also find the intentionally failed first pipeline.
func (d *GitLabDriver) ScopeConsumerCanary(ctx context.Context, repo Repo, iid int64, trigger Trigger) (RunResult, error) {
	project := d.projectURL(repo)
	var scoped struct {
		Protected bool   `json:"protected"`
		Scope     string `json:"environment_scope"`
		Value     string `json:"value"`
	}
	if err := labExchangeJSON(ctx, d.client, http.MethodPut, project+"/variables/"+ConsumerCanaryName, map[string]any{
		variableProtected: true, fieldEnvironmentScope: releaseSigningScope, fieldValue: ConsumerCanaryValue,
	}, &scoped); err != nil {
		return RunResult{}, err
	}
	if !scoped.Protected || scoped.Scope != releaseSigningScope || scoped.Value != ConsumerCanaryValue {
		return RunResult{}, fmt.Errorf("GitLab did not retain the scoped canary: %w", ErrVerification)
	}

	return d.RerunConsumerMR(ctx, repo, iid, trigger)
}

// RerunConsumerMR waits for the specific pipeline created by this rerun.
func (d *GitLabDriver) RerunConsumerMR(ctx context.Context, repo Repo, iid int64, trigger Trigger) (RunResult, error) {
	project := d.projectURL(repo)
	var created gitlabPipeline
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/merge_requests/%d/pipelines", project, iid), struct{}{}, &created); err != nil {
		return RunResult{}, err
	}
	if created.ID <= 0 {
		return RunResult{}, ErrVerification
	}
	var run RunResult
	err := observeLab(ctx, func() (bool, error) {
		var pipeline gitlabPipeline
		if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/pipelines/%d", project, created.ID), &pipeline); err != nil {
			return false, err
		}
		if pipeline.ID != created.ID || !pipeline.matches(trigger) {
			return false, ErrVerification
		}
		if pipeline.finishedOrBlocked() {
			run = RunResult{Repo: repo, HeadSHA: pipeline.SHA, ID: strconv.FormatInt(pipeline.ID, 10), Status: pipeline.Status, Conclusion: pipeline.Status, WebURL: pipeline.WebURL}

			return true, nil
		}

		return false, nil
	})

	return run, err
}

// ConsumerChecks requires actual successful tasks for each consumer-named
// check component; an otherwise green pipeline with skipped checks won't do.
func (d *GitLabDriver) ConsumerChecks(ctx context.Context, run RunResult, names, tags []string) error {
	var jobs []checkJob
	if err := labGetJSON(ctx, d.client, d.projectURL(run.Repo)+"/pipelines/"+run.ID+"/jobs?per_page=100", &jobs); err != nil {
		return err
	}
	labels := slices.Sorted(slices.Values(tags))
	for _, name := range names {
		if !slices.ContainsFunc(jobs, func(job checkJob) bool { return job.matches(run, name, labels) }) {
			return fmt.Errorf("missing successful consumer check %s: %w", name, ErrVerification)
		}
	}

	return nil
}
