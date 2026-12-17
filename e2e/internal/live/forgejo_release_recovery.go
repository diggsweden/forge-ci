// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
)

// ReleaseCheckpoint retains the original task identities across cancellation
// and the native job rerun.
type ReleaseCheckpoint struct {
	Run     RunResult
	trigger Trigger
	labels  []string
	before  releaseAttempts
	stage   ReleaseStage
}

// ReleaseStage selects the last successful producer before interruption.
type ReleaseStage int

// Interruption points before and after the build artifact upload.
const (
	AfterPreparation ReleaseStage = iota
	AfterBuild
	AfterNPMBuild
)

type releaseAttempts map[string]forgeJob

const releasePublisher = "Publish: signed release"
const releaseFileBuild = "Build: release files"

func (stage ReleaseStage) afterBuild() bool {
	return stage == AfterBuild || stage == AfterNPMBuild
}

func (a releaseAttempts) handoff(stage ReleaseStage) handoffAttempts {
	if stage.afterBuild() {
		// The publication caller is replaced on expansion. The summary
		// is the downstream job whose identity survives both attempts.
		return handoffAttempts{producer: a[releaseFileBuild], hold: a["release-checkpoint"], consumer: a[releaseSummary]}
	}

	return handoffAttempts{
		producer: a[prepareReleaseCommit],
		hold:     a["release-checkpoint"],
		consumer: a[releaseFileBuild],
	}
}

func (d *ForgejoDriver) releaseAttempts(ctx context.Context, run RunResult) (releaseAttempts, error) {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return nil, err
	}
	attempts := make(releaseAttempts)
	ids := make(map[int64]bool)
	for _, j := range jobs {
		if j.ID <= 0 || ids[j.ID] || j.Task == nil || j.Attempt < 1 || strconv.FormatInt(j.Run, 10) != run.ID || attempts[j.Name].ID != 0 {
			return nil, fmt.Errorf("invalid release job %q in run %s: %w", j.Name, run.ID, ErrVerification)
		}
		ids[j.ID] = true
		attempts[j.Name] = j
	}

	return attempts, nil
}

func (a releaseAttempts) stoppedAt(status string, labels []string, stage ReleaseStage) error {
	h := a.handoff(stage)
	if h.consumer.Task == nil || !h.held(status, labels) || a["Prepare: release"].Status != conclusionSuccess ||
		a[releasePublisher].ID == 0 || a[releaseSummary].ID == 0 {
		return fmt.Errorf("expected release checkpoint %s with downstream jobs withheld: %w", status, ErrVerification)
	}

	return a.checkPublisher(labels, stage)
}

func (a releaseAttempts) checkPublisher(labels []string, stage ReleaseStage) error {
	var extraNeeds []string
	versionJob := "Prepare: version"
	extraJobs := 0
	if stage.afterBuild() {
		extraNeeds = []string{"release-checkpoint"}
	}
	if stage == AfterNPMBuild {
		versionJob = "Prepare: version (node, npm)"
		extraJobs = 2
		if a["Check: packages"].ID == 0 || a["Publish: package"].ID == 0 {
			return fmt.Errorf("missing npm checkpoint jobs: %w", ErrVerification)
		}
	}
	preparation := preparationJobs(versionJob)
	if len(a) != len(preparation)+6+extraJobs || !a[releasePublisher].unexpandedPublisher(extraNeeds...) {
		return fmt.Errorf("expected unexpanded publication caller at checkpoint: %w", ErrVerification)
	}

	return a.checkStoppedJobs(labels, stage, preparation)
}

func (a releaseAttempts) checkStoppedJobs(labels []string, stage ReleaseStage, preparation []string) error {
	preparation = append(preparation, prepareReleaseCommit)
	if stage.afterBuild() {
		preparation = append(preparation, releaseFileBuild)
	}
	for _, name := range preparation {
		if !a[name].ran(conclusionSuccess, labels) {
			return fmt.Errorf("expected successful preparation %q: %w", name, ErrVerification)
		}
	}
	for name, job := range a {
		if job.Attempt != 1 {
			return fmt.Errorf("unexpected attempt %d for %q: %w", job.Attempt, name, ErrVerification)
		}
		if name == "Prepare: release" || name == "release-checkpoint" || slices.Contains(preparation, name) {
			continue
		}
		if !job.withheld() {
			return fmt.Errorf("unexpected dependent task %d for %q (%s): %w", *job.Task, name, job.Status, ErrVerification)
		}
	}

	return nil
}

// WaitReleaseCheckpoint observes the live hold before requesting cancellation.
func (d *ForgejoDriver) WaitReleaseCheckpoint(ctx context.Context, repo Repo, trigger Trigger, labels []string, stage ReleaseStage) (ReleaseCheckpoint, error) {
	checkpoint := ReleaseCheckpoint{
		Run:     RunResult{Repo: repo, HeadSHA: trigger.HeadSHA},
		trigger: Trigger{Kind: trigger.Kind, HeadSHA: trigger.HeadSHA, Workflow: trigger.Workflow},
		labels:  labels,
		stage:   stage,
	}
	err := observeLab(ctx, func() (bool, error) {
		current, err := d.checkpointRun(ctx, repo, trigger)
		if err != nil {
			return false, err
		}
		if current.Status != forgejoRunning {
			return false, nil
		}
		checkpoint.Run.ID, checkpoint.Run.WebURL = strconv.FormatInt(current.ID, 10), current.HTMLURL
		checkpoint.before, err = d.releaseAttempts(ctx, checkpoint.Run)
		if err != nil || checkpoint.before["release-checkpoint"].Status != forgejoRunning {
			return false, err
		}
		if err := checkpoint.before.stoppedAt(forgejoRunning, labels, stage); err != nil {
			return false, err
		}

		return true, d.verifyEmpty(ctx, d.repoURL(repo)+"/releases")
	})

	return checkpoint, err
}

// CancelPreparedRelease verifies that cancellation stopped the original hold
// without dispatching its dependants or publishing a release.
func (d *ForgejoDriver) CancelPreparedRelease(ctx context.Context, checkpoint ReleaseCheckpoint) error {
	run := checkpoint.Run
	base := d.repoURL(run.Repo)
	if err := labSendJSON(ctx, d.client, http.MethodPost, base+"/actions/runs/"+run.ID+"/cancel", struct{}{}); err != nil {
		return err
	}
	stopped, err := d.WaitForRun(ctx, run.Repo, checkpoint.trigger)
	if err != nil {
		return err
	}
	if stopped.ID != run.ID || stopped.Status != forgejoCancelled {
		return fmt.Errorf("expected cancelled release run %s, got %s %s: %w", run.ID, stopped.ID, stopped.Status, ErrVerification)
	}
	attempts, err := d.releaseAttempts(ctx, run)
	if err != nil {
		return err
	}
	if err = attempts.stoppedAt(forgejoCancelled, checkpoint.labels, checkpoint.stage); err != nil {
		return err
	}
	for name, old := range checkpoint.before {
		if j := attempts[name]; j.ID != old.ID || *j.Task != *old.Task {
			return fmt.Errorf("cancellation changed job or task for %q: %w", name, ErrVerification)
		}
	}

	return d.verifyEmpty(ctx, base+"/releases")
}

// VerifyNextPatchHistory requires only the cancelled request and successful
// patch request, with a release solely for the latter.
func (d *ForgejoDriver) VerifyNextPatchHistory(ctx context.Context, first, next RunResult) error {
	if first.Repo.ID <= 0 || first.Repo.ID != next.Repo.ID || first.ID == next.ID || first.HeadSHA == next.HeadSHA || next.Release.TagName == "" {
		return ErrVerification
	}
	want := map[string]string{first.ID: first.HeadSHA, next.ID: next.HeadSHA}

	return d.verifyLifecycle(ctx, first.Repo, next.Release.TagName, want, first.ID)
}

// RerunPreparedRelease reruns only the checkpoint and its dependants.
func (d *ForgejoDriver) RerunPreparedRelease(ctx context.Context, checkpoint ReleaseCheckpoint) (RunResult, error) {
	run := checkpoint.Run
	if err := d.ConfigureAuth(ctx, run.Repo, nil, map[string]string{"HANDOFF_RELEASED": "yes"}); err != nil {
		return run, err
	}
	base := d.repoURL(run.Repo) + "/actions"
	url := fmt.Sprintf("%s/jobs/%d/rerun", base, checkpoint.before["release-checkpoint"].ID)
	if err := labSendJSON(ctx, d.client, http.MethodPost, url, struct{}{}); err != nil {
		return run, err
	}
	err := observeLab(ctx, func() (bool, error) {
		final, done, err := d.pollLatestRun(ctx, base+"/runs", checkpoint.trigger)
		if err != nil || !done {
			return false, err
		}
		attempts, err := d.releaseAttempts(ctx, run)
		if err != nil || final.ID == run.ID && final.Status == forgejoCancelled && attempts["release-checkpoint"].Attempt < 2 {
			return false, err
		}
		if err := checkpoint.verifyRerun(final, attempts); err != nil {
			return false, err
		}
		run.Status, run.Conclusion = final.Status, final.Conclusion

		return true, d.VerifyOnlyRun(ctx, run)
	})

	return run, err
}

func (c ReleaseCheckpoint) verifyRerun(final RunResult, attempts releaseAttempts) error {
	handoff := attempts.handoff(c.stage)
	if final.ID != c.Run.ID || !final.Succeeded() || !handoff.resumed(c.before.handoff(c.stage), c.labels) {
		return fmt.Errorf("release run %s ended %s, checkpoint attempt %d: %w", final.ID, final.Status, handoff.hold.Attempt, ErrVerification)
	}
	for name, old := range c.before {
		// Forgejo 17 replaces the blocked workflow_call placeholder when
		// build outputs become available. Every other job must survive.
		if name == releasePublisher {
			continue
		}
		job := attempts[name]
		if !job.preservesCheckpoint(old) {
			return fmt.Errorf("rerun replaced job or repeated preparation %q: %w", name, ErrVerification)
		}
	}

	if attempts[releaseSignJob].Attempt != 1 {
		return fmt.Errorf("expected one signing attempt: %w", ErrVerification)
	}

	return attempts.checkPublication(c.before[releasePublisher], c.labels)
}

func (j forgeJob) preservesCheckpoint(old forgeJob) bool {
	return j.ID == old.ID && (old.Status != conclusionSuccess ||
		j.Status == old.Status && j.Attempt == 1 && *j.Task == *old.Task)
}

func (a releaseAttempts) checkPublication(placeholder forgeJob, labels []string) error {
	caller := a[releasePublisher]
	if caller.ID <= placeholder.ID || !caller.ran(conclusionSuccess, nil) {
		return fmt.Errorf("expected expanded runnerless publication caller, job %d -> %d: %w", placeholder.ID, caller.ID, ErrVerification)
	}
	for _, name := range []string{"Check: signing settings", "Build: release hand-off", releaseSignJob, releasePublishJob, releaseSummary} {
		if !a[name].ran(conclusionSuccess, labels) {
			return fmt.Errorf("missing successful %q after rerun: %w", name, ErrVerification)
		}
	}

	return nil
}
