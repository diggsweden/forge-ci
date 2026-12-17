// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	linkedBranch     = "snapshot-check"
	snapshotPassword = "SNAPSHOT_REGISTRY_PASSWORD"
	snapshotWorkflow = "snapshot.yml"
)

// ConfigureLinkedSnapshot follows VerifyUnpublished and the quality gate.
// Only the package publisher is installed before the merge triggers a build.
func (d *ForgejoDriver) ConfigureLinkedSnapshot(ctx context.Context, review RunResult, path string) error {
	if err := d.verifyLinkedRepo(ctx, review); err != nil {
		return err
	}
	base := d.repoURL(review.Repo)
	trigger := linkedReviewTrigger(review, linkedBranch)
	if err := d.verifyLinkedRuns(ctx, base, map[string]Trigger{review.ID: trigger}); err != nil {
		return err
	}
	parent, err := d.verifyOpenPR(ctx, base, trigger, review.Repo.openedPR)
	if err != nil {
		return err
	}
	if err = d.verifyBranches(ctx, base, map[string]string{defaultBranch: parent, linkedBranch: review.HeadSHA}); err != nil {
		return err
	}
	if err = d.verifyEmpty(ctx, base+"/tags", base+"/releases", base+"/keys", base+"/actions/secrets"); err != nil {
		return err
	}
	_, err = d.ConfigurePackagePublisher(ctx, review.Repo, path, snapshotPassword)

	return err
}

// ProvisionLinkedReleaseKeys admits only the reviewed merge after the caller
// has verified its snapshot artifacts and independently read back the image.
func (d *ForgejoDriver) ProvisionLinkedReleaseKeys(ctx context.Context, review, snapshot RunResult, bot *SSHSigner, encrypted, password string) error {
	if err := d.verifyLinkedRepo(ctx, review); err != nil {
		return err
	}
	repo := review.Repo
	base := d.repoURL(repo)
	if err := d.verifyLinkedMerge(ctx, base, review, snapshot); err != nil {
		return err
	}
	if err := d.verifyEmpty(ctx, base+"/tags", base+"/releases", base+"/keys"); err != nil {
		return err
	}
	var secrets []struct{ Name string }
	if err := labGetJSON(ctx, d.client, base+"/actions/secrets", &secrets); err != nil {
		return err
	}
	if len(secrets) != 1 || secrets[0].Name != snapshotPassword {
		return fmt.Errorf("expected only the snapshot publisher: %w", ErrVerification)
	}

	return d.installReleaseKeys(ctx, repo, bot, encrypted, password)
}

func (d *ForgejoDriver) verifyLinkedRepo(ctx context.Context, review RunResult) error {
	repo := review.Repo
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if repo.Owner != d.endpoint.Owner() || !strings.HasPrefix(repo.Name, d.session.RunPrefix()+"lifecycle-") || !linkedReview(review) {
		return ErrVerification
	}
	var current struct {
		formatMetadata
		Format string `json:"object_format_name"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo), &current); err != nil {
		return err
	}
	private, err := d.releaseVisibility(repo, current.formatMetadata)
	if err != nil || private != (repo.ObjectFormat == formatSHA256) || current.Format != "" && current.Format != repo.ObjectFormat {
		return fmt.Errorf("unexpected linked repository: %w", ErrVerification)
	}

	return nil
}

func linkedReview(review RunResult) bool {
	repo := review.Repo

	return review.Succeeded() && matchesFormat(review.HeadSHA, repo.ObjectFormat) && repo.openedPR != nil &&
		repo.openedPR.openAt(linkedReviewTrigger(review, linkedBranch))
}

func linkedReviewTrigger(review RunResult, branch string) Trigger {
	return Trigger{Kind: TriggerPR, Workflow: "pullrequest.yml", BaseBranch: defaultBranch, Branch: branch, HeadSHA: review.HeadSHA}
}

func sameReviewedRepo(repo, other Repo) bool {
	return repo.ID > 0 && other.ID == repo.ID && other.Owner == repo.Owner && other.Name == repo.Name &&
		other.openedPR == repo.openedPR && other.CloneURL == repo.CloneURL && other.ObjectFormat == repo.ObjectFormat
}

func (d *ForgejoDriver) verifyLinkedMerge(ctx context.Context, base string, review, snapshot RunResult) error {
	if !matchesFormat(snapshot.HeadSHA, review.Repo.ObjectFormat) {
		return ErrVerification
	}
	var pulls []pull
	if err := labGetJSON(ctx, d.client, base+"/pulls?state=all", &pulls); err != nil {
		return err
	}
	if len(pulls) != 1 || !pulls[0].mergedFrom(*review.Repo.openedPR) || pulls[0].Merge != snapshot.HeadSHA {
		return fmt.Errorf("unexpected merged pull request: %w", ErrVerification)
	}
	if err := d.verifyBranches(ctx, base, map[string]string{defaultBranch: snapshot.HeadSHA, linkedBranch: review.HeadSHA}); err != nil {
		return err
	}

	return d.VerifyMergeSnapshotRuns(ctx, review, snapshot, linkedBranch)
}

// VerifyMergeSnapshotRuns requires exactly the original review and the main
// push that built the snapshot, before a release request is signed.
func (d *ForgejoDriver) VerifyMergeSnapshotRuns(ctx context.Context, review, snapshot RunResult, branch string) error {
	pr := linkedReviewTrigger(review, branch)
	if !sameReviewedRepo(review.Repo, snapshot.Repo) || review.Repo.openedPR == nil || !review.Repo.openedPR.openAt(pr) {
		return ErrVerification
	}
	if !review.Succeeded() || !snapshot.Succeeded() || review.ID == snapshot.ID ||
		review.HeadSHA == "" || snapshot.HeadSHA == "" || review.HeadSHA == snapshot.HeadSHA {
		return ErrVerification
	}

	return d.verifyLinkedRuns(ctx, d.repoURL(review.Repo), map[string]Trigger{
		review.ID:   pr,
		snapshot.ID: {Kind: TriggerPush, Workflow: snapshotWorkflow, BaseBranch: defaultBranch, HeadSHA: snapshot.HeadSHA},
	})
}

type linkedWorkflowRun struct {
	workflowRun
	PrettyRef    string `json:"prettyref"`
	RefDeleted   *bool  `json:"is_ref_deleted"`
	EventPayload string `json:"event_payload"`
}

func (run linkedWorkflowRun) matchesPush(trigger Trigger) bool {
	// Forgejo shortens both branch and tag names in prettyref. The stored
	// push webhook is JSON encoded inside a string and retains the full ref.
	var push struct {
		Ref   string `json:"ref"`
		After string `json:"after"`
	}

	return run.PrettyRef == trigger.BaseBranch && run.RefDeleted != nil && !*run.RefDeleted &&
		json.Unmarshal([]byte(run.EventPayload), &push) == nil &&
		push.Ref == "refs/heads/"+trigger.BaseBranch && push.After == trigger.HeadSHA
}

func (d *ForgejoDriver) verifyLinkedRuns(ctx context.Context, base string, want map[string]Trigger) error {
	var listed struct {
		Runs []linkedWorkflowRun `json:"workflow_runs"`
	}
	if err := labGetJSON(ctx, d.client, base+"/actions/runs?limit=10", &listed); err != nil {
		return err
	}
	if len(listed.Runs) != len(want) {
		return ErrVerification
	}
	for _, run := range listed.Runs {
		id := strconv.FormatInt(run.ID, 10)
		trigger, ok := want[id]
		if !ok || run.ID <= 0 || run.Status != conclusionSuccess || !run.matches(trigger) {
			return fmt.Errorf("unexpected linked workflow run %s: %w", id, ErrVerification)
		}
		if trigger.Kind == TriggerPush && !run.matchesPush(trigger) {
			return fmt.Errorf("expected linked run %s from a push to %s: %w", id, trigger.BaseBranch, ErrVerification)
		}
		delete(want, id)
	}

	return nil
}
