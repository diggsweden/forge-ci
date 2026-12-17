// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package lanetime_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

func TestCleanup_InterruptedLaneSharesGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var budget lanetime.Budget
		work, cancel := context.WithCancel(budget.WithBudget(t.Context()))
		start := time.Now()
		budget.Interrupt(start)
		cancel()

		scratch, stop := lanetime.CleanupContext(work, 2*time.Minute)
		defer stop()
		<-scratch.Done()
		if time.Since(start) != 2*time.Minute {
			t.Fatal("scratch cleanup lost its detached timeout")
		}
		budget.Interrupt(time.Now())
		layer, stopLayer := lanetime.CleanupContext(work, 2*time.Minute)
		defer stopLayer()
		<-layer.Done()
		if time.Since(start) != 2*time.Minute+50*time.Second {
			t.Fatal("layer cleanup did not use the remaining shared budget")
		}
		late, stopLate := lanetime.CleanupContext(work, time.Minute)
		defer stopLate()
		if !errors.Is(late.Err(), context.DeadlineExceeded) {
			t.Fatal("late cleanup borrowed from the audit")
		}
		time.Sleep(5 * time.Second)
		audit, stopAudit := budget.AuditContext(work)
		defer stopAudit()
		<-audit.Done()
		if elapsed := time.Since(start); elapsed != 3*time.Minute+50*time.Second ||
			lanetime.KillAfter-elapsed != 10*time.Second || lanetime.Cleanup-lanetime.KillAfter != time.Minute {
			t.Fatalf("audit ended at %s; expected event drain and verdict reserves", elapsed)
		}
	})
}

func TestCleanup_OrdinaryCancellationDoesNotStartGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var budget lanetime.Budget
		work, cancel := context.WithCancel(budget.WithBudget(t.Context()))
		cancel()
		time.Sleep(lanetime.Cleanup)
		start := time.Now()
		clean, stop := lanetime.CleanupContext(work, 2*time.Minute)
		defer stop()
		<-clean.Done()
		if time.Since(start) != 2*time.Minute {
			t.Fatal("ordinary cancellation shortened detached cleanup")
		}
	})
}
