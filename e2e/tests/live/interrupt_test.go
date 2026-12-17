// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

// Exercise the actual TestMain and cleanup path without a provider session.
func TestOfflineInterruptedSuite(t *testing.T) {
	if dir := os.Getenv("FORGE_CI_INTERRUPT_FIXTURE"); dir != "" {
		ctx := workContext(t)
		t.Cleanup(func() {
			clean, cancel := lanetime.CleanupContext(ctx, lanetime.KillAfter)
			defer cancel()
			deadline, ok := clean.Deadline()
			if ctx.Err() == nil || !ok || clean.Err() != nil || time.Until(deadline) > lanetime.KillAfter-time.Minute {
				t.Fatal("interruption did not leave bounded cleanup and an audit reserve")
			}
			if err := os.WriteFile(filepath.Join(dir, "cleaned"), []byte("done"), 0o600); err != nil {
				t.Error(err)
			}
		})
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()

		return
	}
	for _, mode := range []string{"interrupt", "terminate", "launcher"} {
		t.Run(mode, func(t *testing.T) { interruptSuite(t, mode) })
	}
}

func interruptSuite(t *testing.T, mode string) {
	t.Helper()
	dir := t.TempDir()
	guard := t.TempDir()
	ctx, cancel := context.WithTimeout(workContext(t), 15*time.Second)
	defer cancel()
	binary, lookupErr := os.Executable()
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestOfflineInterruptedSuite$")
	cmd.Env = []string{"FORGE_CI_INTERRUPT_FIXTURE=" + dir, "FORGE_CI_E2E_LANE_GUARD=" + guard}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Fatalf("fixture exited before interruption: %v", err)
		case <-tick.C:
		}
	}
	var err error
	switch mode {
	case "interrupt":
		err = cmd.Process.Signal(os.Interrupt)
	case "terminate":
		err = cmd.Process.Signal(syscall.SIGTERM)
	case "launcher":
		err = os.Remove(guard)
	}
	if err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := <-done; !errors.As(err, &exit) || exit.ExitCode() != 130 {
		t.Fatalf("expected interrupted exit, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "cleaned")); err != nil || string(data) != "done" {
		t.Fatalf("missing cleanup after interruption: %v", err)
	}
}
