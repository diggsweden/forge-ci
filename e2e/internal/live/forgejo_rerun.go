// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
)

type handoffAttempts struct {
	producer, hold, consumer forgeJob
}

func handoffJobs(jobs []forgeJob, run string) (handoffAttempts, error) {
	byName := make(map[string]forgeJob)
	ids := make(map[int64]bool)
	for _, job := range jobs {
		if job.ID <= 0 || ids[job.ID] || job.Task == nil || strconv.FormatInt(job.Run, 10) != run {
			return handoffAttempts{}, ErrVerification
		}
		ids[job.ID] = true
		byName[job.Name] = job
	}
	h := handoffAttempts{byName["produce"], byName["hold"], byName["verify"]}
	if len(jobs) != 3 || h.producer.ID == 0 || h.hold.ID == 0 || h.consumer.ID == 0 {
		return handoffAttempts{}, ErrVerification
	}

	return h, nil
}

func (h handoffAttempts) held(status string, labels []string) bool {
	return h.producer.Attempt == 1 && h.producer.ran(conclusionSuccess, labels) &&
		h.hold.Attempt == 1 && h.hold.ran(status, labels) && h.consumer.withheld()
}

func (h handoffAttempts) resumed(before handoffAttempts, labels []string) bool {
	return h.producer.ID == before.producer.ID && h.producer.Attempt == 1 && h.producer.ran(conclusionSuccess, labels) &&
		*h.producer.Task == *before.producer.Task && h.hold.ID == before.hold.ID && h.hold.Attempt == 2 &&
		h.hold.ran(conclusionSuccess, labels) && *h.hold.Task != *before.hold.Task &&
		h.consumer.ID == before.consumer.ID && h.consumer.ran(conclusionSuccess, labels)
}

// RerunHandoff cancels a held run, then reruns only the hold and dependants.
// The consumer must download the producer's first-attempt artifact.
func (d *ForgejoDriver) RerunHandoff(ctx context.Context, repo Repo, trigger Trigger, labels []string) (RunResult, error) {
	base := d.repoURL(repo) + "/actions"
	run, before, err := d.waitHandoff(ctx, repo, trigger, labels)
	if err != nil {
		return run, err
	}
	ids, err := d.RunArtifacts(ctx, run, "release-control")
	if err != nil {
		return run, err
	}
	markers, err := d.handoffHashes(ctx, run, ids["release-control"])
	if err != nil {
		return run, err
	}
	if err = labSendJSON(ctx, d.client, http.MethodPost, base+"/runs/"+run.ID+"/cancel", struct{}{}); err != nil {
		return run, err
	}
	if err = d.checkCanceledHandoff(ctx, run, trigger, before, labels); err != nil {
		return run, err
	}
	if err = d.ConfigureAuth(ctx, repo, nil, map[string]string{"HANDOFF_RELEASED": "yes"}); err != nil {
		return run, err
	}
	if err = labSendJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/jobs/%d/rerun", base, before.hold.ID), struct{}{}); err != nil {
		return run, err
	}
	if err = d.checkResumedHandoff(ctx, run, trigger, before, labels, markers); err != nil {
		return run, err
	}

	if err = d.checkHandoffInventory(ctx, run, ids["release-control"]); err != nil {
		return run, err
	}
	run.Status, run.Conclusion = conclusionSuccess, conclusionSuccess

	return run, d.VerifyOnlyRun(ctx, run)
}

func (d *ForgejoDriver) checkHandoffInventory(ctx context.Context, run RunResult, original int64) error {
	var rows []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(run.Repo)+"/actions/runs/"+run.ID+"/artifacts", &rows); err != nil {
		return err
	}
	if rows == nil || len(rows) > 1 || len(rows) == 1 && (rows[0].ID != original || rows[0].Name != "release-control") {
		return fmt.Errorf("unexpected artifact after rerun of %s: %w", run.ID, ErrVerification)
	}

	return nil
}

// Forgejo 17 marks run artifacts pending deletion on a job rerun. Capture
// the original by ID before cancellation and match each downloaded file
// in the consumer's own task log, independent of later API visibility.
func (d *ForgejoDriver) handoffHashes(ctx context.Context, run RunResult, id int64) ([]string, error) {
	body, err := d.ArtifactZip(ctx, run.Repo, id, 1<<20)
	if err != nil {
		return nil, err
	}
	files, err := ReadArtifactZip(body, "", map[string]int64{
		"current.digest": 256, "stale.digest": 256, "dist/payload.bin": 256, "dist/payload.bin.sigstore.json": 256,
	}, 1024)
	if err != nil {
		return nil, err
	}
	markers := make([]string, 0, len(files))
	for name, data := range files {
		markers = append(markers, fmt.Sprintf("%x  handoff/%s", sha256.Sum256(data), name))
	}

	return markers, nil
}

func (d *ForgejoDriver) checkpointRun(ctx context.Context, repo Repo, trigger Trigger) (workflowRun, error) {
	var listed struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	err := labGetJSON(ctx, d.client, d.repoURL(repo)+"/actions/runs", &listed)
	if err != nil || len(listed.Runs) == 0 {
		return workflowRun{}, err
	}
	current := listed.Runs[0]
	if len(listed.Runs) != 1 || current.ID <= 0 || !current.matches(trigger) {
		return workflowRun{}, ErrVerification
	}
	if forgejoTerminal(current.Status) {
		run := RunResult{ID: strconv.FormatInt(current.ID, 10)}
		d.addFailedJobLogs(ctx, repo, trigger.Workflow, &run)

		return workflowRun{}, fmt.Errorf("run %d ended %s before interruption checkpoint: %s: %w",
			current.ID, current.Status, run.FailureMarkers(), ErrVerification)
	}

	return current, nil
}

func (d *ForgejoDriver) waitHandoff(ctx context.Context, repo Repo, trigger Trigger, labels []string) (RunResult, handoffAttempts, error) {
	run := RunResult{Repo: repo, HeadSHA: trigger.HeadSHA}
	var before handoffAttempts
	err := observeLab(ctx, func() (bool, error) {
		current, err := d.checkpointRun(ctx, repo, trigger)
		if err != nil || current.ID == 0 {
			return false, err
		}
		run.ID, run.WebURL = strconv.FormatInt(current.ID, 10), current.HTMLURL
		if current.Status == forgejoRunning {
			before, err = d.readHandoff(ctx, run)

			return before.held(forgejoRunning, labels), err
		}

		return false, nil
	})

	return run, before, err
}

func (d *ForgejoDriver) readHandoff(ctx context.Context, run RunResult) (handoffAttempts, error) {
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return handoffAttempts{}, err
	}

	return handoffJobs(jobs, run.ID)
}

func (d *ForgejoDriver) checkCanceledHandoff(ctx context.Context, run RunResult, trigger Trigger, before handoffAttempts, labels []string) error {
	stopped, err := d.WaitForRun(ctx, run.Repo, trigger)
	if err != nil {
		return err
	}
	h, err := d.readHandoff(ctx, run)
	if err != nil || stopped.ID != run.ID || stopped.Status != forgejoCancelled || !h.held(forgejoCancelled, labels) ||
		h.hold.ID != before.hold.ID || *h.hold.Task != *before.hold.Task {
		return fmt.Errorf("run %s did not stop at hold %d: %w", run.ID, before.hold.ID, ErrVerification)
	}

	return nil
}

func (d *ForgejoDriver) checkResumedHandoff(ctx context.Context, run RunResult, trigger Trigger, before handoffAttempts, labels, markers []string) error {
	// The API can still show the cancelled run immediately after the POST.
	return observeLab(ctx, func() (bool, error) {
		final, done, err := d.pollLatestRun(ctx, d.repoURL(run.Repo)+"/actions/runs", trigger)
		if err != nil || !done {
			return false, err
		}
		jobs, err := d.readHandoff(ctx, run)
		if err != nil || final.Status == forgejoCancelled && jobs.hold.Attempt < 2 {
			return false, err
		}
		if final.ID != run.ID || !final.Succeeded() || !jobs.resumed(before, labels) {
			return false, fmt.Errorf("run %s %s: producer %s/%d hold %s/%d consumer %s/%d: %w", run.ID, final.Status,
				jobs.producer.Status, jobs.producer.Attempt, jobs.hold.Status, jobs.hold.Attempt, jobs.consumer.Status, jobs.consumer.Attempt, ErrVerification)
		}

		return true, d.verifyGateLog(ctx, run.Repo, jobs.consumer, markers)
	})
}
