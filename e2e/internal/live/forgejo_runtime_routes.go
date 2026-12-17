// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"slices"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// ForgejoRuntimeJobs separates successful runner tasks from workflow callers.
type ForgejoRuntimeJobs struct {
	Builders, Ordinary, Callers []string
}

// RuntimeJobs checks the routes of a single first-attempt inventory against
// the same native pools selected for the runtime caller.
func (d *ForgejoDriver) RuntimeJobs(ctx context.Context, run RunResult) (ForgejoRuntimeJobs, error) {
	var inventory ForgejoRuntimeJobs
	builder, err := ForgejoRuntimeBuilder(d.Endpoint())
	if err != nil {
		return inventory, err
	}
	ordinary, ok := d.Endpoint().Runners.Ordinary(labcontract.LinuxAMD64)
	if !ok || len(ordinary.Tags) == 0 || slices.Equal(ordinary.Tags, builder.Tags) {
		return inventory, fmt.Errorf("expected distinct ordinary and Buildah runtime routes: %w", ErrMissingInput)
	}
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return inventory, err
	}
	seen := make(map[int64]bool)
	for _, job := range jobs {
		if !job.firstAttempt(run.ID) || seen[job.ID] {
			return inventory, fmt.Errorf("invalid runtime job %d %q attempt=%d run=%d: %w", job.ID, job.Name, job.Attempt, job.Run, ErrVerification)
		}
		seen[job.ID] = true
		if err := inventory.record(job, builder.Tags, ordinary.Tags); err != nil {
			return inventory, err
		}
	}

	return inventory, nil
}

func (inventory *ForgejoRuntimeJobs) record(job forgeJob, builder, ordinary []string) error {
	switch {
	case job.Status == conclusionSuccess && len(job.Labels) == 0:
		inventory.Callers = append(inventory.Callers, job.Name)
	case job.ran(conclusionSuccess, builder):
		inventory.Builders = append(inventory.Builders, job.Name)
	case job.ran(conclusionSuccess, ordinary):
		inventory.Ordinary = append(inventory.Ordinary, job.Name)
	default:
		return fmt.Errorf("unexpected runtime job %q status=%s task=%d labels=%v: %w", job.Name, job.Status, *job.Task, job.Labels, ErrVerification)
	}

	return nil
}
