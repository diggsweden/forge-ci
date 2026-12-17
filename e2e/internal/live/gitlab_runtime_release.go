// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

// RuntimeReleaseTag is the stable version used to check minor and major aliases.
const RuntimeReleaseTag = "v1.2.3"

// ProtectRuntimeTags grants maintainer creation only for the two fixture tags.
func (d *GitLabDriver) ProtectRuntimeTags(ctx context.Context, repo Repo) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if err := d.protectTag(ctx, repo, "release-request/"+RuntimeReleaseTag); err != nil {
		return err
	}

	return d.protectTag(ctx, repo, RuntimeReleaseTag)
}

// PromoteRuntimeRelease creates an annotated final tag on the original request
// commit. An additional build, child pipeline or unrelated push invalidates it.
func (d *GitLabDriver) PromoteRuntimeRelease(ctx context.Context, request RunResult, targets []string, builder int64) (RunResult, error) {
	project := d.projectURL(request.Repo)
	before, err := d.checkRuntimeRequest(ctx, request, targets, builder)
	if err != nil {
		return RunResult{}, err
	}
	payload := struct {
		Name    string `json:"tag_name"`
		Ref     string `json:"ref"`
		Message string `json:"message"`
	}{RuntimeReleaseTag, request.HeadSHA, "Runtime release " + RuntimeReleaseTag}
	if err = labSendJSON(ctx, d.client, http.MethodPost, project+"/repository/tags", payload); err != nil {
		return RunResult{}, err
	}
	final, err := d.WaitForRun(ctx, request.Repo, Trigger{Kind: TriggerTag, Tag: RuntimeReleaseTag, HeadSHA: request.HeadSHA, Timeout: lanetime.ReleaseWait})
	if err != nil {
		return RunResult{}, err
	}
	if !final.Succeeded() || final.ID == request.ID {
		return final, fmt.Errorf("runtime release pipeline %s: %s: %w", final.ID, final.FailureMarkers(), ErrVerification)
	}
	if err := d.checkRuntimePromotionJobs(ctx, request, final.ID, before, builder); err != nil {
		return final, err
	}

	return final, d.runtimeHistory(ctx, request, final.ID)
}

func (d *GitLabDriver) checkRuntimePromotionJobs(ctx context.Context, request RunResult, finalID string, before map[string]handoffJob, builder int64) error {
	jobs, err := d.runtimeJobHistory(ctx, RunResult{Repo: request.Repo, ID: finalID, HeadSHA: request.HeadSHA})
	if err != nil {
		return err
	}
	if len(jobs) != 1 || jobs[0].Name != "Runtime promote release" || jobs[0].Runner.ID == builder ||
		!jobs[0].ranOn(slices.Sorted(slices.Values(restrictedRunnerTags(d.endpoint)))) {
		return fmt.Errorf("expected only restricted runtime release promotion: %w", ErrVerification)
	}
	history, err := d.runtimeJobHistory(ctx, request)
	if err != nil {
		return err
	}

	return verifyRuntimeOriginals(before, history, 0)
}

func (d *GitLabDriver) checkRuntimeRequest(ctx context.Context, request RunResult, targets []string, builder int64) (map[string]handoffJob, error) {
	if !request.Succeeded() || request.HeadSHA == "" || builder <= 0 {
		return nil, ErrMissingInput
	}
	if _, err := d.repositoryHandle(request.Repo); err != nil {
		return nil, err
	}
	before, err := d.runtimeJobs(ctx, request, builder, targets)
	if err != nil {
		return nil, err
	}

	return before, d.runtimeHistory(ctx, request, "")
}

type runtimeTag struct {
	Name, Message string
	Protected     bool
	Commit        struct{ ID string }
}

func (d *GitLabDriver) runtimeHistory(ctx context.Context, request RunResult, finalID string) error {
	project := d.projectURL(request.Repo)
	want := map[string]string{"release-request/" + RuntimeReleaseTag: request.ID}
	if finalID != "" {
		want[RuntimeReleaseTag] = finalID
	}
	if err := d.waitForHeads(ctx, project+"/repository/branches", map[string]string{defaultBranch: request.HeadSHA}); err != nil {
		return err
	}
	var tags []runtimeTag
	if err := labGetJSON(ctx, d.client, project+"/repository/tags?per_page=3", &tags); err != nil {
		return err
	}
	if err := checkRuntimeTags(tags, want, request.HeadSHA); err != nil {
		return err
	}
	var pipelines []gitlabPipeline
	if err := labGetJSON(ctx, d.client, project+"/pipelines?per_page=3", &pipelines); err != nil {
		return err
	}
	if err := checkRuntimePipelines(pipelines, want, request.HeadSHA); err != nil {
		return err
	}

	return d.verifyEmpty(ctx, project+"/pipelines?source=parent_pipeline")
}

func checkRuntimePipelines(pipelines []gitlabPipeline, want map[string]string, sha string) error {
	if len(pipelines) != len(want) {
		return fmt.Errorf("unexpected runtime pipeline count: %w", ErrVerification)
	}
	for _, p := range pipelines {
		if p.Status != conclusionSuccess || p.Source != string(TriggerPush) || p.SHA != sha || want[p.Ref] != strconv.FormatInt(p.ID, 10) {
			return fmt.Errorf("unexpected runtime pipeline %d: %w", p.ID, ErrVerification)
		}
		delete(want, p.Ref)
	}

	return nil
}

func checkRuntimeTags(tags []runtimeTag, want map[string]string, sha string) error {
	if len(tags) != len(want) {
		return fmt.Errorf("unexpected runtime tag count: %w", ErrVerification)
	}
	seen := make(map[string]string)
	for _, ref := range tags {
		if !ref.Protected || ref.Message == "" || ref.Commit.ID != sha || want[ref.Name] == "" || seen[ref.Name] != "" {
			return fmt.Errorf("unexpected runtime release tag identity: %w", ErrVerification)
		}
		seen[ref.Name] = want[ref.Name]
	}

	return nil
}
