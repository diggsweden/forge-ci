// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package runner implements `forge-ci platform request-runner`: the first job
// of a workflow whose later job builds container images asks a lender for an
// ephemeral runner, then that job waits on the lent runner's labels.
package runner

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/lender"
)

// ttlMinutes is how long the lent runner waits for the job that needs it:
// long enough for a VM to boot, short enough that a forgotten runner does
// not idle for hours.
const ttlMinutes = 20

// RequestInput drives Request.
type RequestInput struct {
	// Arch is the architecture of the job the runner is for.
	Arch string
	// LenderName names the lender in the summary, e.g. "github:example-org/runner-lender".
	// Empty means no lender is configured and nothing is requested.
	LenderName string
}

// Request asks lend for one ephemeral runner. A nil lend is the installation
// that has its own container-capable runners: the job runs, says so, and the
// waiting job finds those runners by the same labels. Either way the summary
// names what the next job waits for.
func Request(ctx context.Context, lend lender.Lender, out io.Writer, in RequestInput) error {
	arch, err := lender.ParseArch(in.Arch)
	if err != nil {
		return err
	}

	if lend == nil {
		_, _ = fmt.Fprintf(out, "No runner lender is configured: the linux/%s container job runs on the pool, or on the runners CI_RUNNER_LABEL_CONTAINER names when that is set.\n", arch)

		return nil
	}

	if in.LenderName == "" {
		return fmt.Errorf("a lender needs a name for the summary: %w", errs.ErrUsage)
	}

	req := lender.Request{Arch: arch, TTL: ttlMinutes * time.Minute}
	if err := lend.Request(ctx, req); err != nil {
		return fmt.Errorf("request a linux/%s runner from %s: %w", arch, in.LenderName, err)
	}

	_, _ = fmt.Fprintf(out, "Requested one ephemeral linux/%s runner from %s; it waits up to %d minutes for the container job that needs it.\n", arch, in.LenderName, ttlMinutes)

	return nil
}
