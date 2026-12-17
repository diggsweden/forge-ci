// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// StagePromotionScope limits the destination grant to the promotion job.
	StagePromotionScope = "acceptance/stage-promotion"
	promotionJob        = "Promote: images"
	promotionFault      = "FIXTURE_FAIL_AFTER_PROMOTION"
)

// ProvisionStagePromotion grants only registry access to the private destination.
func (d *GitLabDriver) ProvisionStagePromotion(ctx context.Context, t *testing.T, source, dest Repo) {
	t.Helper()
	if source.ID == dest.ID {
		t.Fatal("stage promotion requires distinct projects")
	}
	project := d.registryProject(ctx, t, source, true)
	if err := d.snapshotProtection(ctx, project); err != nil {
		t.Fatal(err)
	}
	user, token := d.ProjectPublisher(ctx, t, dest)
	defer clear(token)
	for _, variable := range []projectVariable{
		{Key: "FIXTURE_STAGE_USER", Value: user, Scope: StagePromotionScope},
		{Key: "FIXTURE_STAGE_TOKEN", Value: string(token), Scope: StagePromotionScope, Masked: true},
	} {
		if err := d.setProtectedVariable(ctx, project, variable); err != nil {
			t.Fatal(err)
		}
	}
}

func promotionAttempt(jobs []handoffJob, downstream string) (handoffJob, error) {
	index, err := pipelineJobIndex(jobs)
	if err != nil || len(index) != 3 || index[promotionJob].ID <= 0 || index[promotionJob].Optional {
		return handoffJob{}, ErrVerification
	}
	for _, name := range []string{releasePublishJob, "Publish: tidy up"} {
		job := index[name]
		if job.Status != downstream || job.Optional || downstream != conclusionSuccess && job.Runner.ID != 0 {
			return handoffJob{}, fmt.Errorf("unexpected job %s (%s): %w", name, job.Status, ErrVerification)
		}
	}

	return index[promotionJob], nil
}

func (d *GitLabDriver) originalPromotion(ctx context.Context, pipeline, status string) (int64, error) {
	var jobs []handoffJob
	if err := labGetJSON(ctx, d.client, pipeline+"/jobs?include_retried=true", &jobs); err != nil {
		return 0, err
	}

	job, err := promotionAttempt(jobs, jobSkipped)
	if err != nil {
		return 0, err
	}
	if job.Status != status {
		return 0, ErrVerification
	}

	return job.ID, nil
}

// CancelPromotion stops one running scratch job only after its trace names
// the exact pushed commit and attempt. Never repeat an uncertain POST.
func (d *GitLabDriver) CancelPromotion(ctx context.Context, repo Repo, head string) (RunResult, error) {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	trigger := Trigger{Kind: TriggerPush, BaseBranch: defaultBranch, HeadSHA: head}
	pipeline, first, err := d.promotionCheckpoint(ctx, project, trigger)
	if err != nil {
		return RunResult{}, err
	}
	var canceled handoffJob
	if err = labExchangeJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/jobs/%d/cancel", project, first), struct{}{}, &canceled); err != nil {
		return RunResult{}, err
	}
	if canceled.ID != first || canceled.Name != promotionJob {
		return RunResult{}, ErrVerification
	}
	run, err := d.WaitForRun(ctx, repo, trigger)
	if err != nil {
		return RunResult{}, err
	}
	if run.ID != strconv.FormatInt(pipeline, 10) || run.Status != gitlabCanceled {
		return RunResult{}, fmt.Errorf("expected canceled pipeline %d, got %s (%s): %w", pipeline, run.ID, run.Status, ErrVerification)
	}
	actual, err := d.originalPromotion(ctx, project+"/pipelines/"+run.ID, gitlabCanceled)
	if err != nil || actual != first {
		return RunResult{}, fmt.Errorf("expected canceled promotion %d and skipped dependants: %w", first, ErrVerification)
	}

	return run, nil
}

func (d *GitLabDriver) promotionCheckpoint(ctx context.Context, project string, trigger Trigger) (int64, int64, error) {
	var pipeline, first int64
	err := observeLab(ctx, func() (bool, error) {
		id, err := d.requestParent(ctx, project, trigger)
		if err != nil || id == 0 {
			return false, err
		}
		pipeline = id
		var jobs []handoffJob
		err = labGetJSON(ctx, d.client, fmt.Sprintf("%s/pipelines/%d/jobs?include_retried=true", project, id), &jobs)
		if err != nil || len(jobs) == 0 {
			return false, err
		}
		job, err := promotionAttempt(jobs, "created")
		if err != nil || stopped(job.Status) || job.Status == conclusionSuccess {
			return false, ErrVerification
		}
		if job.Status != gitlabRunning || job.Runner.ID <= 0 {
			return false, nil
		}
		first = job.ID
		trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, first), 1<<20)

		return gitlabCheckpoint(trace, fmt.Sprintf("PROMOTION_WRITTEN:%s:%d:END", trigger.HeadSHA, first)), err
	})

	return pipeline, first, err
}

var gitlabTraceFrame = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z \d\d[OE][+ ]|\x1b\[[0-9;]*m`)

// A trace read can end mid-line. Ignore runner framing and color, but
// preserve command prefixes, whitespace and progress output.
func gitlabCheckpoint(trace, marker string) bool {
	for line := range strings.Lines(trace) {
		if output, complete := strings.CutSuffix(line, "\n"); complete &&
			gitlabTraceFrame.ReplaceAllString(strings.TrimSuffix(output, "\r"), "") == marker {
			return true
		}
	}

	return false
}

// Promotion describes the staged and final names for one immutable image.
type Promotion struct {
	Role      string `json:"role"`
	Ref       string `json:"ref"`
	Digest    string `json:"digest"`
	Candidate string `json:"candidate_tag"`
	Final     string `json:"final_tag"`
	// Independent registry observations, never passed to the promoting job.
	QAPointer string `json:"-"`
	Previous  string `json:"-"`
}

type promotionRecord struct {
	Source    string `json:"source_ref"`
	Final     string `json:"final_tag"`
	Existed   *bool  `json:"final_existed"`
	Version   int    `json:"version"`
	Stage     string `json:"stage"`
	Candidate string `json:"candidate_tag"`
	Moving    []struct {
		Tag      string `json:"tag"`
		Previous string `json:"previous_digest"`
	} `json:"moving_tags"`
}

func (r promotionRecord) matches(image Promotion) bool {
	if r.Version != 2 || r.Existed == nil || *r.Existed ||
		(r.Source != image.Ref && r.Source != image.Candidate+"@"+image.Digest) {
		return false
	}
	if image.QAPointer != "" {
		return r.matchesQA(image)
	}

	return r.Stage == "" && len(r.Moving) == 0 && r.Final == image.Final
}

func (r promotionRecord) matchesQA(image Promotion) bool {
	return r.Stage == "qa" && r.Final == "" && r.Candidate == image.Candidate && len(r.Moving) == 1 &&
		r.Moving[0].Tag == image.QAPointer && image.Previous != "" && r.Moving[0].Previous == image.Previous
}

func checkJournal(body string, images []Promotion) error {
	pending := make(map[string]Promotion, len(images))
	for _, image := range images {
		pending[cmp.Or(image.QAPointer, image.Final)] = image
	}
	if len(pending) == 0 || len(pending) != len(images) {
		return ErrVerification
	}
	for line := range strings.Lines(body) {
		var record promotionRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return err
		}
		key := record.Final
		if len(record.Moving) == 1 {
			key = record.Moving[0].Tag
		}
		image, ok := pending[key]
		if !ok || !record.matches(image) {
			return ErrVerification
		}
		delete(pending, key)
	}
	if len(pending) != 0 {
		return ErrVerification
	}

	return nil
}

// RetryPromotion checks the failed attempt's pre-write state before allowing
// a native job retry. Re-reading by original job ID rules out replacing it
// with the new attempt's view of an already-existing release.
func (d *GitLabDriver) RetryPromotion(ctx context.Context, repo Repo, run RunResult, images []Promotion) (string, error) {
	if run.Status != gitlabFailed && run.Status != gitlabCanceled {
		return "", ErrVerification
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	pipeline := project + "/pipelines/" + run.ID
	first, err := d.originalPromotion(ctx, pipeline, run.Status)
	if err != nil {
		return "", err
	}
	job := fmt.Sprintf("%s/jobs/%d", project, first)
	artifact := job + "/artifacts/_release-promote/image-promotions.jsonl"
	original, err := labGetText(ctx, d.client, artifact, 1<<20)
	if err != nil {
		return "", err
	}
	if err = checkJournal(original, images); err != nil {
		return "", fmt.Errorf("original promotion journal: %w", err)
	}
	if err = d.retryJob(ctx, project, run, first); err != nil {
		return "", err
	}
	again, err := labGetText(ctx, d.client, artifact, 1<<20)
	if err != nil {
		return "", err
	}
	if again != original {
		return "", fmt.Errorf("original journal changed: %w", ErrVerification)
	}

	return original, nil
}

func (d *GitLabDriver) retryJob(ctx context.Context, project string, run RunResult, first int64) error {
	if err := labSendJSON(ctx, d.client, http.MethodPut, project+"/variables/"+promotionFault, map[string]string{fieldValue: "false"}); err != nil {
		return err
	}
	retry, err := d.retryAndWait(ctx, project, run, first, promotionJob)
	if err != nil {
		return err
	}
	pipeline := project + "/pipelines/" + run.ID
	var history []handoffJob
	if err := labGetJSON(ctx, d.client, pipeline+"/jobs?include_retried=true", &history); err != nil {
		return err
	}

	return verifyPromotionRetry(history, first, retry, run.Status)
}

func (d *GitLabDriver) retryAndWait(ctx context.Context, project string, run RunResult, first int64, name string) (int64, error) {
	var retry handoffJob
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/jobs/%d/retry", project, first), struct{}{}, &retry); err != nil {
		return 0, err
	}
	if retry.ID <= 0 || retry.ID == first || retry.Name != name {
		return 0, ErrVerification
	}
	if err := d.waitRetry(ctx, project, retry); err != nil {
		return 0, err
	}

	return retry.ID, d.waitPromotionPipeline(ctx, project+"/pipelines/"+run.ID, run)
}

// GitLab's default job list hides superseded attempts. Remove exactly the
// observed original and require a unique successful job for each stage.
func verifyPromotionRetry(history []handoffJob, first, retry int64, status string) error {
	var original handoffJob
	current := slices.DeleteFunc(history, func(job handoffJob) bool {
		if job.ID != first {
			return false
		}
		original = job

		return true
	})
	if len(history)-len(current) != 1 || original.Name != promotionJob || original.Status != status || original.Optional {
		return ErrVerification
	}
	job, err := promotionAttempt(current, conclusionSuccess)
	if err != nil || job.ID != retry || job.Status != conclusionSuccess {
		return ErrVerification
	}

	return nil
}

func (d *GitLabDriver) waitRetry(ctx context.Context, project string, retry handoffJob) error {
	job := fmt.Sprintf("%s/jobs/%d", project, retry.ID)
	for {
		var attempt handoffJob
		if err := labGetJSON(ctx, d.client, job, &attempt); err != nil {
			return err
		}
		if attempt.ID != retry.ID || attempt.Name != retry.Name {
			return ErrVerification
		}
		switch attempt.Status {
		case gitlabFailed, gitlabCanceled, jobSkipped:
			return fmt.Errorf("retry %d %s: %w", retry.ID, attempt.Status, ErrVerification)
		case conclusionSuccess:
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (d *GitLabDriver) waitPromotionPipeline(ctx context.Context, pipeline string, run RunResult) error {
	for {
		var current gitlabPipeline
		if err := labGetJSON(ctx, d.client, pipeline, &current); err != nil {
			return err
		}
		if !current.matches(Trigger{Kind: TriggerPush, BaseBranch: defaultBranch, HeadSHA: run.HeadSHA}) || strconv.FormatInt(current.ID, 10) != run.ID {
			return ErrVerification
		}
		switch current.Status {
		case conclusionSuccess:
			return nil
		case gitlabCanceled, jobSkipped, gitlabFailed:
			return fmt.Errorf("retry %s: %w", current.Status, ErrVerification)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}
