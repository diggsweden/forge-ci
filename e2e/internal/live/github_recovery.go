// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"strconv"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-github/v91/github"
)

// Tags reads the complete tag inventory of the confirmed scratch package.
func (p *ScratchPackage) Tags(ctx context.Context) ([]string, error) {
	ref, err := name.NewRepository(githubRegistry+"/"+p.repo.Owner+"/"+p.repo.Name, name.StrictValidation)
	if err != nil || !p.matchesRegistryRepo(ref) {
		return nil, ErrMissingInput
	}
	tags, err := remote.List(ref, remote.WithContext(ctx), remote.WithAuth(&authn.Basic{Username: p.actor, Password: p.token}))
	if err != nil {
		return nil, ErrVerification
	}

	return tags, nil
}

// RecoveryAttempt records the requested attempt and any retained original jobs.
type RecoveryAttempt struct {
	Run       RunResult
	Jobs      map[string]*github.WorkflowJob
	Original  map[string]*github.WorkflowJob
	Artifacts map[string]*github.Artifact
}

// ConfigureRecovery admits only the seeded main commit. A lost variable
// creation response must not be turned into an update of an existing value.
func (d *GitHubDriver) ConfigureRecovery(ctx context.Context, seed RunResult, key, password, public, ledger, digest string) error {
	repo := seed.Repo
	if err := d.recoveryTarget(ctx, repo, seed.HeadSHA); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"RECOVERY_PUBLIC_KEY": public, "RECOVERY_LEDGER": ledger, "CHECKPOINT_DIGEST": digest,
	} {
		if _, err := d.client.API().Actions.CreateRepoVariable(ctx, repo.Owner, repo.Name, github.ActionsCreateVariableRequest{Name: name, Value: value}); err != nil {
			return err
		}
	}

	return d.setSecrets(ctx, repo, map[string]string{"RECOVERY_KEY": key, "RECOVERY_PASSWORD": password})
}

func (d *GitHubDriver) recoveryTarget(ctx context.Context, repo Repo, head string) error {
	if _, err := d.client.ReadPrivateArtifacts(ctx, repo.Name, repo.ID); err != nil {
		return err
	}
	if !d.approvedGitHubOwner(repo) || len(head) != 40 {
		return ErrVerification
	}

	return d.checkGitHubMain(ctx, repo, true, head)
}

// DispatchRecovery starts a recovery workflow and follows its run receipt.
func (d *GitHubDriver) DispatchRecovery(ctx context.Context, seed RunResult, mode, original string) (RecoveryAttempt, error) {
	repo := seed.Repo
	if err := d.recoveryTarget(ctx, repo, seed.HeadSHA); err != nil {
		return RecoveryAttempt{}, err
	}
	if mode != "promote" && mode != "mismatch" && mode != "rollback" || (mode == "rollback") != (original != "") {
		return RecoveryAttempt{}, ErrMissingInput
	}
	receipt, _, err := d.client.API().Actions.CreateWorkflowDispatchEventByFileName(ctx, repo.Owner, repo.Name, "recovery.yml",
		github.CreateWorkflowDispatchEventRequest{Ref: defaultBranch, ReturnRunDetails: new(true), Inputs: map[string]any{"mode": mode, "original": original}})
	if err != nil {
		return RecoveryAttempt{}, err
	}
	if receipt.GetWorkflowRunID() <= 0 {
		return RecoveryAttempt{}, ErrVerification
	}

	return d.recoveryAttempt(ctx, repo, seed.HeadSHA, receipt.GetWorkflowRunID(), 1)
}

// RetryRecovery rereads the admitted job immediately before the only retry.
func (d *GitHubDriver) RetryRecovery(ctx context.Context, first RecoveryAttempt) (RecoveryAttempt, error) {
	repo, head := first.Run.Repo, first.Run.HeadSHA
	id, err := githubRunID(first.Run)
	if err != nil {
		return RecoveryAttempt{}, err
	}
	if err = d.recoveryTarget(ctx, repo, head); err != nil {
		return RecoveryAttempt{}, err
	}
	current, err := d.recoveryAttempt(ctx, repo, head, id, 1)
	if err != nil {
		return RecoveryAttempt{}, err
	}
	if !sameFailedPromotion(current, first) {
		return RecoveryAttempt{}, ErrVerification
	}
	if _, err := d.client.API().Actions.RerunJobByID(ctx, repo.Owner, repo.Name, current.Jobs["promote"].GetID()); err != nil {
		return RecoveryAttempt{}, err
	}

	return d.recoveryAttempt(ctx, repo, head, id, 2)
}

func sameFailedPromotion(current, first RecoveryAttempt) bool {
	job := current.Jobs["promote"]
	if current.Run.Conclusion != conclusionFailure || job.GetConclusion() != conclusionFailure || job.GetID() != first.Jobs["promote"].GetID() ||
		len(current.Artifacts) != 2 || len(first.Artifacts) != 2 {
		return false
	}
	for _, name := range []string{"checkpoint", "recovery-1"} {
		item := current.Artifacts[name]
		if item == nil || item.GetID() != first.Artifacts[name].GetID() || item.GetDigest() != first.Artifacts[name].GetDigest() {
			return false
		}
	}

	return true
}

func (d *GitHubDriver) recoveryAttempt(ctx context.Context, repo Repo, head string, id int64, attempt int) (RecoveryAttempt, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	api := d.client.API().Actions
	out := RecoveryAttempt{Run: RunResult{ID: strconv.FormatInt(id, 10), Repo: repo, HeadSHA: head}, Jobs: make(map[string]*github.WorkflowJob)}
	run, err := d.waitRecoveryRun(ctx, repo, head, id, attempt)
	if err != nil {
		return out, err
	}
	out.Run.Status, out.Run.Conclusion = run.GetStatus(), run.GetConclusion()
	all, resp, err := api.ListWorkflowJobs(ctx, repo.Owner, repo.Name, id, &github.ListWorkflowJobsOptions{Filter: githubAll, PerPage: 100})
	if err != nil {
		return out, err
	}
	if !completeGitHubJobs(all, resp) {
		return out, ErrVerification
	}
	if err = out.recordJobs(all.Jobs, id, attempt); err != nil {
		return out, err
	}
	items, resp, err := api.ListWorkflowRunArtifacts(ctx, repo.Owner, repo.Name, id, nil)
	if err != nil {
		return out, err
	}
	if !completeGitHubArtifacts(items, resp) {
		return out, ErrVerification
	}
	err = out.recordArtifacts(items.Artifacts)

	return out, err
}

func (d *GitHubDriver) waitRecoveryRun(ctx context.Context, repo Repo, head string, id int64, attempt int) (*github.WorkflowRun, error) {
	for {
		run, _, err := d.client.API().Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
		if err != nil {
			return nil, err
		}
		if run.GetRunAttempt() < 1 || run.GetRunAttempt() > attempt || !d.matchesRecoveryRun(run, repo, head, id) {
			return nil, ErrVerification
		}
		if run.GetRunAttempt() == attempt && run.GetStatus() == githubCompleted {
			return run, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func (d *GitHubDriver) matchesRecoveryRun(run *github.WorkflowRun, repo Repo, head string, id int64) bool {
	return run.GetID() == id && run.GetRepository().GetID() == repo.ID && run.GetHeadRepository().GetID() == repo.ID &&
		run.GetHeadSHA() == head && run.GetHeadBranch() == defaultBranch && run.GetActor().GetID() == d.doc.Actor.ID &&
		run.GetTriggeringActor().GetID() == d.doc.Actor.ID && run.GetEvent() == "workflow_dispatch" && run.GetPath() == ".github/workflows/recovery.yml"
}

func (out *RecoveryAttempt) recordJobs(all []*github.WorkflowJob, id int64, attempt int) error {
	seen := map[int64]bool{}
	out.Original = make(map[string]*github.WorkflowJob)
	for _, job := range all {
		jobs := out.Jobs
		if job.GetRunAttempt() != int64(attempt) {
			if job.GetRunAttempt() != 1 {
				return ErrVerification
			}
			jobs = out.Original
		}
		if job.GetID() <= 0 || seen[job.GetID()] || jobs[job.GetName()] != nil || !completedGitHubJob(job, id, out.Run.HeadSHA) {
			return ErrVerification
		}
		seen[job.GetID()] = true
		jobs[job.GetName()] = job
	}

	return nil
}

func (out *RecoveryAttempt) recordArtifacts(items []*github.Artifact) error {
	out.Artifacts = make(map[string]*github.Artifact)
	for _, item := range items {
		if item.GetID() <= 0 || item.GetDigest() == "" || item.GetSizeInBytes() <= 0 || item.GetSizeInBytes() > 1<<20 || item.GetExpired() || out.Artifacts[item.GetName()] != nil {
			return ErrVerification
		}
		out.Artifacts[item.GetName()] = item
	}

	return nil
}
