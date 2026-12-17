// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Use the real recipe, launcher and go test process, but make the only
// selectable package an offline fixture. Its leaf fails only after cleanup.
func TestRecipeInterruption(t *testing.T) {
	just, err := exec.LookPath("just")
	if err != nil {
		t.Skip("recipe interruption requires just")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	recipe, err := os.ReadFile(filepath.Join(root, "justfile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "justfile"), recipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cmd", "internal"} {
		if err := os.Symlink(filepath.Join(root, name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/diggsweden/forge-ci/e2e\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "tests"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "cmd/live-verdict/testdata"), filepath.Join(dir, "tests/live")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"group", "just"} {
		t.Run(mode, func(t *testing.T) {
			evidence := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", `export RECIPE_PID=$$; exec "$@"`, "sh", just, "live", "^TestGate$")
			cmd.Dir = dir
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "GOWORK=off", "GOPROXY=off",
				"GOMAXPROCS=" + os.Getenv("GOMAXPROCS"), "GOTOOLCHAIN=auto",
				"FORGE_CI_E2E_EVIDENCE_DIR=" + evidence, "FORGE_CI_E2E_REQUIRED_TESTS=TestGate/gitlab", "SIGNAL_TARGET=" + mode}
			// A pipe inherited by an orphan would make Wait appear to wait
			// for cleanup even if just had already exited.
			log := filepath.Join(evidence, "recipe.log")
			file, err := os.Create(log)
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stdout, cmd.Stderr = file, file
			err = cmd.Run()
			_ = file.Close()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 130 {
				out, _ := os.ReadFile(log)
				t.Fatalf("expected interrupted exit, got %v: %s", err, out)
			}
			got := readVerdict(t, evidence)
			if !got.Interrupted || got.Accepted || len(got.Failed) != 1 || got.Failed[0] != "TestGate/gitlab" {
				t.Fatalf("missing cleanup result: %+v", got)
			}
		})
	}
}
