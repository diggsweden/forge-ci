// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"slices"
)

// OpenNextCandidate requires exactly the old main and the new candidate
// before opening the MR. MergeReviewed independently pins the source SHA.
func (d *GitLabDriver) OpenNextCandidate(ctx context.Context, repo Repo, main string, candidate Trigger) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if main == "" || candidate.HeadSHA == "" || candidate.HeadSHA == main ||
		candidate.BaseBranch != defaultBranch || candidate.Branch == "" || candidate.Kind != TriggerPR {
		return ErrVerification
	}

	return d.openMR(ctx, repo, pushedPR{base: defaultBranch, baseSHA: main, head: candidate.Branch, headSHA: candidate.HeadSHA})
}

// VerifyConsecutiveDelivery checks both release requests against one final
// inventory. The release-only policy creates no MR or branch build.
func (d *GitLabDriver) VerifyConsecutiveDelivery(ctx context.Context, first, next RunResult) error {
	if first.Repo.ID <= 0 || first.Repo.ID != next.Repo.ID || first.ID == next.ID ||
		first.Release.TagName == next.Release.TagName {
		return ErrVerification
	}
	project, child1, err := d.releaseChild(ctx, first.Repo, first, conclusionSuccess)
	if err != nil {
		return err
	}
	_, child2, err := d.releaseChild(ctx, next.Repo, next, conclusionSuccess)
	if err != nil {
		return err
	}
	if err := d.verifyPlanAndRelease(ctx, project, next, 0, first.Release.TagName, next.Release.TagName); err != nil {
		return err
	}
	var children, parents []gitlabPipeline
	if err := labGetJSON(ctx, d.client, project+"/pipelines?source=parent_pipeline&per_page=3", &children); err != nil {
		return err
	}
	if err := labGetJSON(ctx, d.client, project+"/pipelines?per_page=7", &parents); err != nil {
		return err
	}

	return checkConsecutiveHistory(first, next, child1, child2, children, parents)
}

func checkConsecutiveHistory(first, next RunResult, child1, child2 int64, children, parents []gitlabPipeline) error {
	seen := map[int64]bool{}
	bySHA := map[string][]gitlabPipeline{}
	for _, p := range parents {
		bySHA[p.SHA] = append(bySHA[p.SHA], p)
	}
	if len(bySHA) != 4 || len(parents) != 6 || len(children) != 2 || child1 == child2 {
		return ErrVerification
	}
	runs := map[int64]RunResult{child1: first, child2: next}
	for _, child := range children {
		run, ok := runs[child.ID]
		if !ok || seen[child.ID] || !child.successfulChild("release-request/"+run.Release.TagName, run.HeadSHA) {
			return fmt.Errorf("unexpected child pipeline %d: %w", child.ID, ErrVerification)
		}
		seen[child.ID] = true
	}

	return checkConsecutiveParents(bySHA, seen, first, next)
}

func checkConsecutiveParents(bySHA map[string][]gitlabPipeline, seen map[int64]bool, runs ...RunResult) error {
	for _, run := range runs {
		if run.HeadSHA == "" || run.Release.Commit == "" || len(bySHA[run.HeadSHA]) != 1 || len(bySHA[run.Release.Commit]) != 2 {
			return ErrVerification
		}
		history := slices.Concat(bySHA[run.HeadSHA], bySHA[run.Release.Commit])
		if err := (deliveryHistory{}).checkParents(history, seen, run, run.Release.Commit, run.Release.TagName); err != nil {
			return err
		}
	}

	return nil
}
