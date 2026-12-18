// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/go-github/v91/github"
)

// MergeGitHubReview binds the native merge to the original Actions review.
// The scratch change must be one commit directly on the reviewed base.
func (d *GitHubDriver) MergeGitHubReview(ctx context.Context, review RunResult, private bool, branch string) (string, error) {
	repo := review.Repo
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", private); err != nil {
		return "", err
	}
	pr, err := d.reviewedPullRequest(ctx, review, branch)
	if err != nil {
		return "", err
	}
	api := d.client.API()
	head, _, err := api.Git.GetCommit(ctx, repo.Owner, repo.Name, review.HeadSHA)
	if err != nil {
		return "", err
	}
	base := pr.GetBase().GetSHA()
	if len(head.Parents) != 1 || head.Parents[0].GetSHA() != base {
		return "", ErrVerification
	}

	return d.mergeReviewedHead(ctx, review, pr.GetNumber(), base, head.GetTree().GetSHA())
}

func (d *GitHubDriver) mergeReviewedHead(ctx context.Context, review RunResult, number int, base, tree string) (string, error) {
	api, repo := d.client.API(), review.Repo
	result, _, err := api.PullRequests.Merge(ctx, repo.Owner, repo.Name, number, "",
		&github.PullRequestOptions{SHA: review.HeadSHA, MergeMethod: "merge"})
	if err != nil {
		return "", err
	}
	if !result.GetMerged() || result.GetSHA() == "" {
		return "", fmt.Errorf("PR #%d not merged: %w", number, ErrVerification)
	}
	merge, _, err := api.Git.GetCommit(ctx, repo.Owner, repo.Name, result.GetSHA())
	if err != nil {
		return "", err
	}
	if !matchesReviewedMerge(merge, base, review.HeadSHA, tree) {
		return "", fmt.Errorf("unexpected merge parents or tree: %w", ErrVerification)
	}

	return result.GetSHA(), nil
}

func matchesReviewedMerge(merge *github.Commit, base, head, tree string) bool {
	return len(merge.Parents) == 2 && merge.Parents[0].GetSHA() == base && merge.Parents[1].GetSHA() == head &&
		tree != "" && merge.GetTree().GetSHA() == tree
}

func (d *GitHubDriver) reviewedPullRequest(ctx context.Context, review RunResult, branch string) (*github.PullRequest, error) {
	id, err := githubRunID(review)
	if err != nil {
		return nil, err
	}
	api, repo := d.client.API(), review.Repo
	run, _, err := api.Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
	if err != nil {
		return nil, err
	}
	if !successfulGitHubReview(run, id, review.HeadSHA) {
		return nil, ErrVerification
	}
	linked := run.PullRequests[0]
	pr, _, err := api.PullRequests.Get(ctx, repo.Owner, repo.Name, linked.GetNumber())
	if err != nil {
		return nil, err
	}
	if !matchesScannedPR(pr, linked, review.HeadSHA) || pr.GetHead().GetRepo().GetID() != repo.ID ||
		pr.GetBase().GetRepo().GetID() != repo.ID || pr.GetHead().GetRef() != branch || pr.GetBase().GetRef() != defaultBranch {
		return nil, fmt.Errorf("review no longer matches PR: %w", ErrVerification)
	}

	return pr, nil
}

func successfulGitHubReview(run *github.WorkflowRun, id int64, head string) bool {
	return run.GetID() == id && run.GetRunAttempt() == 1 && run.GetConclusion() == conclusionSuccess &&
		run.GetHeadSHA() == head && run.GetEvent() == string(TriggerPR) && len(run.PullRequests) == 1
}

// DispatchGitHubSnapshot dispatches once. Require GitHub's run receipt so
// a concurrent dispatch at the same commit cannot satisfy this request.
func (d *GitHubDriver) DispatchGitHubSnapshot(ctx context.Context, repo Repo, private bool, workflow string) (string, error) {
	return d.dispatchGitHubWorkflow(ctx, repo, private, workflow, defaultBranch)
}

func (d *GitHubDriver) dispatchGitHubWorkflow(ctx context.Context, repo Repo, private bool, workflow, branch string) (string, error) {
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/"+branch, private); err != nil {
		return "", err
	}
	result, _, err := d.client.API().Actions.CreateWorkflowDispatchEventByFileName(ctx, repo.Owner, repo.Name, workflow,
		github.CreateWorkflowDispatchEventRequest{Ref: branch, ReturnRunDetails: new(true)})
	if err != nil {
		return "", err
	}
	if result.GetWorkflowRunID() <= 0 {
		return "", fmt.Errorf("missing dispatch receipt: %w", ErrVerification)
	}

	return strconv.FormatInt(result.GetWorkflowRunID(), 10), nil
}

// GitHubLifecycleInventory reads even unexpected workflows, tags and drafts.
// A second page always exceeds the disposable fixture's entire inventory.
func (d *GitHubDriver) GitHubLifecycleInventory(ctx context.Context, repo Repo) ([]*github.WorkflowRun, []*github.RepositoryTag, []*github.RepositoryRelease, error) {
	api := d.client.API()
	runs, runResp, err := api.Actions.ListRepositoryWorkflowRuns(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	tags, tr, err := api.Repositories.ListTags(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	releases, rr, err := api.Repositories.ListReleases(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if !completeGitHubRuns(runs, runResp) || tr.NextPage != 0 || rr.NextPage != 0 {
		return nil, nil, nil, ErrVerification
	}
	if err := d.checkLifecycleActors(repo, runs.WorkflowRuns, releases); err != nil {
		return nil, nil, nil, err
	}

	return runs.WorkflowRuns, tags, releases, nil
}

func (d *GitHubDriver) checkLifecycleActors(repo Repo, runs []*github.WorkflowRun, releases []*github.RepositoryRelease) error {
	for _, run := range runs {
		if run.GetRepository().GetID() != repo.ID || run.GetActor().GetID() != d.doc.Actor.ID {
			return fmt.Errorf("run %d is outside the session: %w", run.GetID(), ErrVerification)
		}
	}
	allowSame := os.Getenv("FORGE_CI_E2E_ALLOW_SAME_RELEASE_ACTOR") == "1"
	for _, release := range releases {
		authorID := release.GetAuthor().GetID()
		if authorID <= 0 {
			return fmt.Errorf("expected a release writer: %w", ErrVerification)
		}
		if allowSame {
			if authorID != d.doc.Actor.ID {
				return fmt.Errorf("release author %d is outside the session: %w", authorID, ErrVerification)
			}

			continue
		}
		if authorID == d.doc.Actor.ID {
			return fmt.Errorf("expected a separate release writer: %w", ErrVerification)
		}
	}

	return nil
}

// GitHubPlanSteps binds the release plan to the original attempt, including
// the runtime-image CLI admission that replaced the old per-run CLI archive.
func (d *GitHubDriver) GitHubPlanSteps(ctx context.Context, run RunResult) ([]string, error) {
	id, err := githubRunID(run)
	if err != nil {
		return nil, err
	}
	jobs, resp, err := d.client.API().Actions.ListWorkflowJobsAttempt(ctx, run.Repo.Owner, run.Repo.Name, id, 1, &github.ListOptions{PerPage: 100})
	if err != nil {
		return nil, err
	}
	if !completeGitHubJobs(jobs, resp) {
		return nil, ErrVerification
	}
	var completed []string
	for _, job := range jobs.Jobs {
		if !strings.HasSuffix(job.GetName(), " / Check: plan") {
			continue
		}
		if completed != nil || !terminalGitHubJob(job, id, 1, run.HeadSHA) || job.GetConclusion() != conclusionSuccess {
			return nil, ErrVerification
		}
		completed = successfulGitHubSteps(job)
	}
	if len(completed) == 0 {
		return nil, ErrVerification
	}

	return completed, nil
}

func successfulGitHubSteps(job *github.WorkflowJob) []string {
	completed := make([]string, 0, len(job.Steps))
	for _, step := range job.Steps {
		if step.GetConclusion() == conclusionSuccess {
			completed = append(completed, step.GetName())
		}
	}

	return completed
}

// GitHubRunArchive supports orchestrators with intentionally skipped jobs.
func (d *GitHubDriver) GitHubRunArchive(ctx context.Context, run RunResult, name string, private bool) ([]byte, error) {
	selected, err := d.GitHubRunArtifact(ctx, run, name)
	if err != nil {
		return nil, err
	}

	return d.githubArtifact(ctx, run, selected, private)
}

// GitHubRunArtifact selects one live artifact without requiring every job to run.
func (d *GitHubDriver) GitHubRunArtifact(ctx context.Context, run RunResult, name string) (*github.Artifact, error) {
	id, err := githubRunID(run)
	if err != nil {
		return nil, err
	}
	items, resp, err := d.client.API().Actions.ListWorkflowRunArtifacts(ctx, run.Repo.Owner, run.Repo.Name, id, nil)
	if err != nil {
		return nil, err
	}
	if !completeGitHubArtifacts(items, resp) {
		return nil, fmt.Errorf("incomplete artifact inventory for %s: %w", name, ErrVerification)
	}
	var selected *github.Artifact
	for _, item := range items.Artifacts {
		if item.GetName() == name {
			if selected != nil {
				return nil, ErrVerification
			}
			selected = item
		}
	}
	if selected == nil || selected.GetExpired() {
		return nil, fmt.Errorf("missing or expired artifact %s: %w", name, ErrVerification)
	}

	return selected, nil
}

// GitHubHistory takes a fresh bare copy; never execute or check out remote files.
func (d *GitHubDriver) GitHubHistory(ctx context.Context, repo Repo, private bool, dir string) error {
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", private); err != nil {
		return err
	}

	return d.git(ctx, dir, "clone", "--bare", repo.CloneURL, ".")
}

// GitHubDelivery reads assets by ID, including private binaries larger than
// the draft probe's limit. Only the API request uses the session credential.
func (d *GitHubDriver) GitHubDelivery(ctx context.Context, repo Repo, release *github.RepositoryRelease, dir string, private bool) error {
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", private); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, item := range release.Assets {
		name := item.GetName()
		if seen[name] || !validGitHubAsset(item) {
			return ErrVerification
		}
		seen[name] = true
		body, err := d.openGitHubAsset(ctx, repo, item.GetID(), private)
		if err != nil || body == nil {
			return fmt.Errorf("download %s: %w", name, ErrVerification)
		}
		_, err = saveAsset(body, ReleaseAsset{Name: name, Size: int64(item.GetSize())}, dir)
		_ = body.Close()
		if err != nil {
			return err
		}
	}

	return nil
}

func validGitHubAsset(item *github.ReleaseAsset) bool {
	name := item.GetName()

	return filepath.IsLocal(name) && filepath.Base(name) == name && name != "." &&
		item.GetID() > 0 && item.GetState() == githubUploaded && item.GetSize() > 0
}

// VerifyGitHubSubjects compares already authenticated statements with the
// delivered bytes. Both statements must account for the entire requested set.
func VerifyGitHubSubjects(dir string, sums, statement []byte, expected []string) error {
	subjects, err := checksumSubjects(sums)
	if err != nil {
		return err
	}
	if err := matchProvenance(statement, subjects); err != nil {
		return err
	}
	for _, name := range expected {
		if subjects[name] == "" {
			return fmt.Errorf("unsigned subject %s: %w", name, ErrVerification)
		}
	}
	for name, digest := range subjects {
		if err := VerifyFileSHA256(filepath.Join(dir, name), digest); err != nil {
			return err
		}
	}

	return nil
}

// ProvisionGitHubRequest invokes the trusted FORGE_CI_E2E_PROVISION_RELEASE
// executable as: github OWNER/REPO ID "" lifecycle. It must independently
// authorize the scratch ID, owner, exclusive writers, reviewed main SHA
// (FORGE_CI_E2E_REVIEWED_MERGE), callers, engine and image pins before setting
// RELEASE_TOKEN (separate repository-only contents writer), RELEASE_SSH_SIGNING_KEY,
// RELEASE_COSIGN_PRIVATE_KEY, RELEASE_COSIGN_PASSPHRASE and COSIGN_PUBLIC_KEY
// (variable). No session context or credential is passed to the executable.
func (d *GitHubDriver) ProvisionGitHubRequest(ctx context.Context, repo Repo, private bool, dir, merge, provision, tag string, requester *SSHSigner) error {
	if !filepath.IsAbs(provision) || !matchesFormat(merge, formatSHA1) {
		return ErrMissingInput
	}
	head, err := resolveGitHEAD(ctx, dir, formatSHA1)
	if err != nil || head != merge {
		return ErrVerification
	}
	if err := d.checkGitHubMain(ctx, repo, private, merge); err != nil {
		return err
	}
	if err := d.provisionReviewedRelease(ctx, provision, repo, merge); err != nil {
		return fmt.Errorf("provision reviewed GitHub release: %w", err)
	}
	if err := d.checkGitHubMain(ctx, repo, private, merge); err != nil {
		return err
	}
	if err := d.git(ctx, dir, "config", "user.name", "Lifecycle requester"); err != nil {
		return err
	}
	if err := d.git(ctx, dir, "config", "user.email", requester.Principal); err != nil {
		return err
	}

	return pushTagTrigger(ctx, dir, tag, requester.PrivateKeyPEM, d.git)
}

func (d *GitHubDriver) provisionReviewedRelease(ctx context.Context, provision string, repo Repo, merge string) error {
	if !filepath.IsAbs(provision) {
		return ErrMissingInput
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, provision)
	cmd.Args = append(cmd.Args, d.Name(), repo.Owner+"/"+repo.Name, strconv.FormatInt(repo.ID, 10), "", "lifecycle")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FORGE_CI_E2E_REVIEWED_MERGE=" + merge}

	return cmd.Run()
}

func (d *GitHubDriver) checkGitHubMain(ctx context.Context, repo Repo, private bool, head string) error {
	if err := d.checkGitHubTarget(ctx, repo, "refs/heads/main", private); err != nil {
		return err
	}
	ref, _, err := d.client.API().Git.GetRef(ctx, repo.Owner, repo.Name, "heads/main")
	if err != nil {
		return err
	}
	if ref.GetObject().GetSHA() != head {
		return ErrVerification
	}

	return nil
}
