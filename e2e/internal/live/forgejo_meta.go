// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
)

// ReleaseJobInventory separates successful runner tasks from workflow callers
// and skipped jobs. Trace is for assertions only; never print it.
type ReleaseJobInventory struct {
	Tasks, Callers, Skipped []string
	Trace                   string
}

// ReleaseJobs binds the requested task log to the inventory of one attempt.
func (d *ForgejoDriver) ReleaseJobs(ctx context.Context, run RunResult, labels []string, traceJob string) (ReleaseJobInventory, error) {
	var inventory ReleaseJobInventory
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return inventory, err
	}
	seen := make(map[int64]bool)
	var selected forgeJob
	for _, job := range jobs {
		if !job.firstAttempt(run.ID) || seen[job.ID] {
			return inventory, fmt.Errorf("invalid release job %d: %w", job.ID, ErrVerification)
		}
		seen[job.ID] = true
		task, recordErr := inventory.record(job, labels)
		if recordErr != nil {
			return inventory, recordErr
		}
		if task && job.Name == traceJob {
			if selected.ID != 0 {
				return inventory, fmt.Errorf("duplicate %q task: %w", traceJob, ErrVerification)
			}
			selected = job
		}
	}
	if selected.ID == 0 {
		return inventory, fmt.Errorf("missing %q task: %w", traceJob, ErrVerification)
	}
	inventory.Trace, err = d.jobLog(ctx, run.Repo, selected)

	return inventory, err
}

func (inventory *ReleaseJobInventory) record(job forgeJob, labels []string) (bool, error) {
	switch {
	case job.Status == conclusionSuccess && len(job.Labels) == 0:
		inventory.Callers = append(inventory.Callers, job.Name)
	case job.Status == jobSkipped && job.withheld():
		inventory.Skipped = append(inventory.Skipped, job.Name)
	case job.ran(conclusionSuccess, labels):
		inventory.Tasks = append(inventory.Tasks, job.Name)

		return true, nil
	default:
		return false, fmt.Errorf("unexpected release job %q status=%s labels=%v: %w", job.Name, job.Status, job.Labels, ErrVerification)
	}

	return false, nil
}
