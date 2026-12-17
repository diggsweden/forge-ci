// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// VerifyLifecycleReview checks the review job's runner and branch protection.
func (d *GitLabDriver) VerifyLifecycleReview(ctx context.Context, run RunResult) error {
	if _, err := d.checkJobURL(ctx, run, "check", restrictedRunnerTags(d.endpoint)); err != nil {
		return err
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), run.Repo.ID)

	return d.snapshotProtection(ctx, project)
}

// VerifyLifecycle reconciles the complete top-level history, independently
// of the trigger-specific lookups used while waiting for each phase.
func VerifyLifecycle(ctx context.Context, forge ForgeDriver, review, snapshot, release RunResult, final string) error {
	repo := review.Repo
	want := map[string]string{review.ID: review.HeadSHA, snapshot.ID: snapshot.HeadSHA, release.ID: release.HeadSHA}
	if len(want) != 3 || !linkedLifecycleRuns(review, snapshot, release) {
		return ErrVerification
	}
	tag := release.Release.TagName
	switch driver := forge.(type) {
	case *ForgejoDriver:
		return driver.verifyLifecycle(ctx, repo, tag, want, "")
	case *GitLabDriver:
		_, snapshotID, err := driver.pipelineChild(ctx, repo, snapshot, "Build: snapshot", conclusionSuccess)
		if err != nil {
			return err
		}

		return driver.verifyDelivery(ctx, release, final, tag, deliveryHistory{review: review, snapshot: snapshot, snapshotID: snapshotID})
	default:
		return ErrUnsupported
	}
}

func linkedLifecycleRuns(review, snapshot, release RunResult) bool {
	return review.Repo.ID > 0 && review.Repo.ID == snapshot.Repo.ID && review.Repo.ID == release.Repo.ID &&
		snapshot.HeadSHA == release.HeadSHA && review.HeadSHA != snapshot.HeadSHA
}

func (d *ForgejoDriver) verifyLifecycle(ctx context.Context, repo Repo, tag string, want map[string]string, cancelledID string) error {
	var listed struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/actions/runs?limit=10", &listed); err != nil {
		return err
	}
	for _, run := range listed.Runs {
		id := strconv.FormatInt(run.ID, 10)
		status := conclusionSuccess
		if id == cancelledID {
			status = forgejoCancelled
		}
		if run.CommitSHA == "" || want[id] != run.CommitSHA || run.Status != status {
			return fmt.Errorf("unexpected workflow run %s: %w", id, ErrVerification)
		}
		delete(want, id)
	}
	if len(want) != 0 {
		return ErrVerification
	}

	return d.VerifyOnlyRelease(ctx, repo, tag)
}

// VerifySingleDelivery covers the single-request trial, with no review or snapshot.
func (d *GitLabDriver) VerifySingleDelivery(ctx context.Context, run RunResult, final, tag string) error {
	return d.verifyDelivery(ctx, run, final, tag, deliveryHistory{})
}

// VerifyBuildahDelivery also excludes the pre-dispatch privileged registration
// from the parent plan. GitLab's job tags describe the request, not the runner.
func (d *GitLabDriver) VerifyBuildahDelivery(ctx context.Context, run RunResult, final, tag string, builder int64) error {
	if builder <= 0 {
		return ErrVerification
	}

	return d.verifyDelivery(ctx, run, final, tag, deliveryHistory{privilegedBuilder: builder})
}

type deliveryHistory struct {
	review, snapshot       RunResult
	snapshotID, retryChild int64
	privilegedBuilder      int64
}

func (d *GitLabDriver) verifyDelivery(ctx context.Context, run RunResult, final, tag string, history deliveryHistory) error {
	project, child, err := d.releaseChild(ctx, run.Repo, run, conclusionSuccess)
	if err != nil {
		return err
	}
	if child == history.snapshotID || history.retryChild != 0 && child != history.retryChild {
		return ErrVerification
	}
	if err := d.verifyPlanAndRelease(ctx, project, run, history.privilegedBuilder, tag); err != nil {
		return err
	}
	var children, parents []gitlabPipeline
	if err := labGetJSON(ctx, d.client, project+"/pipelines?source=parent_pipeline&per_page=3", &children); err != nil {
		return err
	}
	if err := labGetJSON(ctx, d.client, project+"/pipelines?per_page=6", &parents); err != nil {
		return err
	}
	seen := map[int64]bool{}
	if err := history.checkChildren(children, seen, child, tag, run.HeadSHA); err != nil {
		return err
	}

	return history.checkParents(parents, seen, run, final, tag)
}

func (d *GitLabDriver) verifyPlanAndRelease(ctx context.Context, project string, run RunResult, privilegedBuilder int64, tags ...string) error {
	jobs, err := d.pipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return err
	}
	ordinary := restrictedRunnerTags(d.endpoint)
	if ordinary == nil || len(jobs) != 1 || jobs[0].Name != "Check: release plan" ||
		!jobs[0].ranOn(slices.Sorted(slices.Values(ordinary))) {
		return fmt.Errorf("expected a single successful release plan on the ordinary route: %w", ErrVerification)
	}
	if jobs[0].Runner.ID == privilegedBuilder {
		return fmt.Errorf("release plan ran on privileged builder %d: %w", privilegedBuilder, ErrVerification)
	}

	return d.verifyReleaseInventory(ctx, project, tags)
}

func (d *GitLabDriver) verifyReleaseInventory(ctx context.Context, project string, tags []string) error {
	var releases []struct {
		Tag string `json:"tag_name"`
	}
	if err := labGetJSON(ctx, d.client, project+"/releases?per_page="+strconv.Itoa(len(tags)+1), &releases); err != nil {
		return err
	}
	want := make(map[string]bool)
	for _, tag := range tags {
		want[tag] = true
	}
	for _, release := range releases {
		if !want[release.Tag] {
			return fmt.Errorf("unexpected release %s: %w", release.Tag, ErrVerification)
		}
		delete(want, release.Tag)
	}
	if len(want) != 0 {
		return fmt.Errorf("incomplete release inventory: %w", ErrVerification)
	}

	return nil
}

func (p gitlabPipeline) successfulChild(ref, sha string) bool {
	return p.ID > 0 && p.Ref != "" && p.Ref == ref && p.Source == gitlabChildSource &&
		p.Status == conclusionSuccess && p.SHA == sha
}

func (h deliveryHistory) checkChildren(children []gitlabPipeline, seen map[int64]bool, child int64, tag, sha string) error {
	refs := map[int64]string{child: "release-request/" + tag}
	if h.snapshotID != 0 {
		refs[h.snapshotID] = defaultBranch
	}
	for _, p := range children {
		if seen[p.ID] || !p.successfulChild(refs[p.ID], sha) {
			return fmt.Errorf("unexpected child pipeline %d: %w", p.ID, ErrVerification)
		}
		seen[p.ID] = true
	}
	if len(seen) != len(refs) {
		return ErrVerification
	}

	return nil
}

// GitLab records two [skip ci] pushes. After a child retry the original
// mirrored parent can stay canceled even though the child has succeeded.
func (h deliveryHistory) checkParents(parents []gitlabPipeline, seen map[int64]bool, run RunResult, final, tag string) error {
	skips := map[string]bool{defaultBranch: true, tag: true}
	want := map[string]Trigger{run.ID: {Kind: TriggerTag, Tag: "release-request/" + tag, HeadSHA: run.HeadSHA}}
	if h.review.ID != "" {
		want[h.review.ID] = Trigger{Kind: TriggerPR, HeadSHA: h.review.HeadSHA}
		want[h.snapshot.ID] = Trigger{Kind: TriggerPush, BaseBranch: defaultBranch, HeadSHA: h.snapshot.HeadSHA}
	}
	for _, parent := range parents {
		if parent.ID <= 0 || seen[parent.ID] {
			return ErrVerification
		}
		seen[parent.ID] = true
		if parent.expectedSkip(final, skips) {
			delete(skips, parent.Ref)

			continue
		}
		id := strconv.FormatInt(parent.ID, 10)
		trigger, expected := want[id]
		if !expected || !parent.matches(trigger) || !h.parentPassed(parent.Status, id == run.ID) {
			return fmt.Errorf("unexpected consumer pipeline %d (%s): %w", parent.ID, parent.Status, ErrVerification)
		}
		delete(want, id)
	}
	if len(want)+len(skips) != 0 {
		return fmt.Errorf("incomplete consumer pipeline history: %w", ErrVerification)
	}

	return nil
}

func (p gitlabPipeline) expectedSkip(sha string, refs map[string]bool) bool {
	return p.Source == "push" && refs[p.Ref] && p.SHA == sha && p.Status == jobSkipped
}

func (h deliveryHistory) parentPassed(status string, release bool) bool {
	return status == conclusionSuccess || release && h.retryChild != 0 && status == gitlabCanceled
}
