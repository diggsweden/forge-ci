// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package lanetime keeps the live launcher and credential admission in sync.
package lanetime

import (
	"context"
	"sync/atomic"
	"time"
)

// The launcher reserves setup time around the pipeline and cleanup time
// between cancellation and the Go test watchdog.
const (
	ReleaseWait = 30 * time.Minute
	Setup       = 5 * time.Minute
	Cleanup     = 5 * time.Minute

	// The launcher kills the process group before writing the verdict.
	// Allow go test to drain its event stream after the final inventory.
	verdictReserve = time.Minute
	KillAfter      = Cleanup - verdictReserve
	drainReserve   = 10 * time.Second
	auditReserve   = time.Minute
)

// Budget belongs to one test binary. Test completion and individual work
// timeouts do not start its clock; only lane interruption does.
type Budget struct {
	interrupted atomic.Pointer[time.Time]
}

type budgetKey struct{}

// Interrupt anchors all remaining cleanup to the first interruption.
func (b *Budget) Interrupt(at time.Time) {
	b.interrupted.CompareAndSwap(nil, &at)
}

// WithBudget associates work with the lane before cleanup is registered.
func (b *Budget) WithBudget(ctx context.Context) context.Context {
	return context.WithValue(ctx, budgetKey{}, b)
}

// Interrupted distinguishes a stopped lane from testing's normal cancellation
// of the test context immediately before cleanup.
func Interrupted(ctx context.Context) bool {
	b, _ := ctx.Value(budgetKey{}).(*Budget)

	return b != nil && b.interrupted.Load() != nil
}

// CleanupContext detaches from work cancellation but never renews the lane
// grace period. Normal cleanup limits (at most two minutes) also fit if the
// lane is interrupted while an operation is already in progress.
func CleanupContext(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	b, _ := ctx.Value(budgetKey{}).(*Budget)

	return b.detached(ctx, limit, auditReserve)
}

// AuditContext lets the final inventory use its reserved minute.
func (b *Budget) AuditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return b.detached(ctx, auditReserve, 0)
}

func (b *Budget) detached(ctx context.Context, limit, reserve time.Duration) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(limit)
	if b != nil {
		if at := b.interrupted.Load(); at != nil {
			if cutoff := at.Add(KillAfter - drainReserve - reserve); cutoff.Before(deadline) {
				deadline = cutoff
			}
		}
	}

	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// Plan returns the pipeline budget and, for extended plans, the only
// selector allowed to use it. Preflight uses the same budget as the launcher.
func Plan(endpoints string, required []string) (time.Duration, string) {
	const gitlab = "gitlab"
	if len(required) == 1 {
		switch {
		case (endpoints == gitlab || endpoints == "forgejo") && required[0] == "TestSelf_RuntimeImages/"+endpoints:
			return 90 * time.Minute, "^TestSelf_RuntimeImages$/^" + endpoints + "$"
		case endpoints == gitlab && required[0] == "TestGitLab_RuntimeRelease/gitlab":
			return 90*time.Minute + ReleaseWait, "^TestGitLab_RuntimeRelease$/^gitlab$"
		case endpoints == gitlab && required[0] == "TestGitLabRelease_Consecutive/gitlab/base":
			return 2 * ReleaseWait, "^TestGitLabRelease_Consecutive$/^gitlab$/^base$"
		}
	}

	return 40 * time.Minute, ""
}
