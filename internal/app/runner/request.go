// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package runner implements `forge-ci platform request-runner`: the first job
// of a workflow whose later job needs a machine the pool cannot provide (one
// that builds container images, or one that runs on macOS) asks a lender for
// an ephemeral runner, then that job waits on the lent runner's labels.
package runner

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/lender"
)

// ttlBounds keep a forgotten runner from idling for hours and a request from
// giving up before a VM has booted.
const (
	minTTLMinutes = 2
	maxTTLMinutes = 180
)

// RequestInput drives Request.
type RequestInput struct {
	// Platform is the os/arch of the job the runner is for, e.g.
	// "darwin/arm64". Exactly one of Platform and Arch is set.
	Platform string
	// Arch is the bare architecture of a Linux job, the form requests took
	// before they named a platform.
	Arch string
	// TTLMinutes is how long the lent runner waits for that job.
	TTLMinutes int
	// LenderName names the lender in the summary, e.g. "github:example-org/runner-lender".
	// Empty means no lender is configured and nothing is requested.
	LenderName string
}

// Request asks lend for one ephemeral runner. A nil lend is the installation
// that has its own container-capable runners: the job runs, says so, and the
// waiting job finds those runners by the same labels. Either way the summary
// names what the next job waits for.
func Request(ctx context.Context, lend lender.Lender, out io.Writer, in RequestInput) error {
	platform, err := requestPlatform(in)
	if err != nil {
		return err
	}

	if in.TTLMinutes < minTTLMinutes || in.TTLMinutes > maxTTLMinutes {
		return fmt.Errorf("runner ttl must be %d to %d minutes, got %d: %w", minTTLMinutes, maxTTLMinutes, in.TTLMinutes, errs.ErrUsage)
	}

	if lend == nil {
		_, _ = fmt.Fprintf(out, "No runner lender is configured: the %s job runs on the installation's own runners its labels name (for a container job, the pool, or the runners CI_RUNNER_LABEL_CONTAINER names when that is set).\n", platform)

		return nil
	}

	if in.LenderName == "" {
		return fmt.Errorf("a lender needs a name for the summary: %w", errs.ErrUsage)
	}

	req := lender.Request{Platform: platform, TTL: time.Duration(in.TTLMinutes) * time.Minute}
	dispatch, err := lend.Request(ctx, req)
	if err != nil {
		return fmt.Errorf("request a %s runner from %s: %w", platform, in.LenderName, err)
	}

	_, _ = fmt.Fprintf(out, "Dispatch accepted by %s for one ephemeral %s runner; registration is not yet verified. The runner waits up to %d minutes for a job.\n", in.LenderName, platform, in.TTLMinutes)
	if dispatch.RunID > 0 {
		_, _ = fmt.Fprintf(out, "Lender workflow run ID: %d.\n", dispatch.RunID)
	} else {
		_, _ = fmt.Fprintln(out, "The lender API did not return a workflow run ID.")
	}

	return nil
}

// requestPlatform reads the one platform a request names, by platform or by
// its legacy Linux architecture.
func requestPlatform(in RequestInput) (lender.Platform, error) {
	switch {
	case in.Platform != "" && in.Arch != "":
		return lender.Platform{}, fmt.Errorf("a runner request names a platform or an architecture, not both: %w", errs.ErrUsage)
	case in.Platform != "":
		return lender.ParsePlatform(in.Platform)
	case in.Arch != "":
		return lender.ParseLinuxArch(in.Arch)
	default:
		return lender.Platform{}, fmt.Errorf("a runner request names its platform: %w", errs.ErrUsage)
	}
}
