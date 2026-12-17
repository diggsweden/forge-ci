// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

var errInterrupted = errors.New("live lane interrupted")

// Keep go test outside the terminal's process group. Killing it on Ctrl-C
// would cut off the event stream and may leave the test binary running.
// The suite observes removal of the guard even if interrupted during build.
func runLane(tags, skip, selector string) error {
	root := os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR")
	required := strings.Fields(os.Getenv("FORGE_CI_E2E_REQUIRED_TESTS"))
	if err := checkPlan(selector, root, required); err != nil {
		return err
	}
	if tags != "live" && tags != "live,hosted" {
		return errUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	wait, dedicated := lanetime.Plan(os.Getenv("LAB_ENDPOINTS"), required)
	if dedicated != "" && (tags != "live" || selector != dedicated) {
		return fmt.Errorf("%w: run the dedicated plan with just live '%s'", errUsage, dedicated)
	}
	work := wait + lanetime.Setup
	lane, cancel := context.WithTimeout(ctx, work)
	defer cancel()
	guard, err := newGuard()
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(guard) }()

	evidence, err := openEvidence(root, required)
	if err != nil {
		return err
	}
	defer evidence.close()

	// #nosec G702 -- lane carries only a plan-selected deadline. The executable
	// and subcommand are fixed; selectors are single flag values, never shell input.
	cmd := exec.CommandContext(lane, "go", "test", "-json", "-count=1")
	cmd.Args = append(cmd.Args, "-timeout="+(work+lanetime.Cleanup).String())
	// Keep each selector in its flag value, even if it starts with a dash.
	cmd.Args = append(cmd.Args, "-tags="+tags, "-skip="+skip, "-run="+selector, "./tests/live")
	cmd.Env = append(os.Environ(), "FORGE_CI_E2E_LANE_GUARD="+guard)
	cmd.Stderr = os.Stderr
	summary, failure := runGuarded(cmd, guard, cancel, lanetime.KillAfter, evidence)
	if lane.Err() != nil {
		failure = errors.Join(errInterrupted, failure)
	}

	return summary.complete(os.Stdout, evidence, required, failure)
}

func newGuard() (string, error) {
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", err
	}

	return os.MkdirTemp(tmp, "forge-ci-lane-")
}

func runGuarded(cmd *exec.Cmd, guard string, cancel context.CancelFunc, grace time.Duration, evidence *laneEvidence) (results, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	events, err := cmd.StdoutPipe()
	if err != nil {
		return results{}, err
	}
	// Go's test timeout starts after compilation. Bound a stuck build or
	// cleanup too, leaving a minute for the verdict before the outer deadline.
	var cutoff *time.Timer
	cmd.Cancel = func() error {
		cutoff = time.AfterFunc(grace, func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = events.Close()
		})

		return os.Remove(guard)
	}
	if err := cmd.Start(); err != nil {
		return results{}, err
	}
	summary, streamErr := collect(events, os.Stdout, evidence)
	if streamErr != nil {
		cancel()
		_, _ = io.Copy(io.Discard, events)
	}
	failure := errors.Join(streamErr, cmd.Wait())
	// Wait synchronizes with the command's cancellation callback.
	if cutoff != nil {
		cutoff.Stop()
	}

	return summary, failure
}
