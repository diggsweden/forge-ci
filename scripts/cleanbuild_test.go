// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// TestCleanBuild_RemovesOnlyDefaultOutputs runs the justfile's clean-build
// recipe in a scratch repository: an overridden or linked bin/ is refused and
// left in place, and the default bin/ and dist/ are removed.
func TestCleanBuild_RemovesOnlyDefaultOutputs(t *testing.T) {
	t.Parallel()

	just, err := exec.LookPath("just")
	if err != nil {
		t.Fatalf("just is required for this fixture: %v; see docs/DEVELOPMENT.md", err)
	}

	recipe := cleanBuildRecipe(t, filepath.Join(reporoot.Path(t), "justfile"))
	work := t.TempDir()
	repo := filepath.Join(work, "repo")
	outside := filepath.Join(work, "outside")
	justfile := filepath.Join(repo, "justfile")

	for _, dir := range []string{filepath.Join(repo, "bin"), filepath.Join(repo, "dist"), outside} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	header := "bin := \"./bin\"\ndist := \"./dist\"\nRED := \"\"\nNC := \"\"\n"
	if err := os.WriteFile(justfile, []byte(header+recipe), 0o600); err != nil {
		t.Fatal(err)
	}

	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) int {
		t.Helper()

		// The binary is the developer's just from PATH running a recipe copied
		// from this repository's own justfile.
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(t.Context(), just, append([]string{"--justfile", justfile}, args...)...)

		output, err := cmd.CombinedOutput()

		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode()
		}

		if err != nil {
			t.Fatalf("just: %v\n%s", err, output)
		}

		return 0
	}

	if status := run("--set", "bin", outside, "clean-build"); status != 2 {
		t.Fatalf("overridden bin: exit %d, want 2", status)
	}

	assertExists(t, canary)
	assertExists(t, filepath.Join(repo, "bin"))

	if status := run("clean-build"); status != 0 {
		t.Fatalf("default outputs: exit %d, want 0", status)
	}

	for _, gone := range []string{filepath.Join(repo, "bin"), filepath.Join(repo, "dist")} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived clean-build: %v", gone, err)
		}
	}

	link := filepath.Join(repo, "bin")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	if status := run("clean-build"); status != 1 {
		t.Fatalf("linked bin: exit %d, want 1", status)
	}

	assertExists(t, canary)

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("linked bin was not kept as a link: %v", err)
	}
}

// cleanBuildRecipe cuts the clean-build recipe, from its header to the first
// blank line, out of the justfile.
func cleanBuildRecipe(t *testing.T, path string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var recipe strings.Builder

	inside := false

	for line := range strings.Lines(string(body)) {
		if !inside && strings.HasPrefix(line, "clean-build:") {
			inside = true
		}

		if !inside {
			continue
		}

		if strings.TrimSpace(line) == "" {
			break
		}

		recipe.WriteString(line)
	}

	if !inside {
		t.Fatalf("%s has no clean-build recipe", path)
	}

	return recipe.String()
}

func assertExists(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s should still exist: %v", path, err)
	}
}
