// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
)

func TestEngineBinaryCheckFailsWithoutBuildAndRecord(t *testing.T) {
	t.Parallel()

	script, err := os.ReadFile("engine-binary.sh")
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "scripts/ci"), 0o700); err != nil {
		t.Fatal(err)
	}

	canonicalWrite(t, filepath.Join(root, "scripts/ci/engine-binary.sh"), string(script), 0o700)
	canonicalWrite(t, filepath.Join(root, "go.mod"), "module x\n\ngo 1.0.0\n", 0o600)

	// A toolchain of the pinned release whose builds all fail.
	fakeGo := filepath.Join(root, "go")
	mockbinary.WriteExecutable(t, fakeGo, []byte("#!/bin/sh\n[ \"$1\" = env ] && { echo go1.0.0; exit 0; }\nexit 1\n"))

	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "scripts/ci/engine-binary.sh"), "check")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + root, "TMPDIR=" + root, "GO=" + fakeGo}

	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("check passed without a build or a record:\n%s", output)
	}

	if strings.Contains(string(output), "checksum matches") {
		t.Fatalf("check reported a match:\n%s", output)
	}
}

// The publish token goes into a quoted curl config line read from standard
// input; a quote, a backslash or a line break in it would end the header and
// could add a curl option, so publish refuses it before anything else runs.
func TestEngineBinaryPublishRefusesATokenThatBreaksTheCurlConfig(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	binary := filepath.Join(root, "forge-ci")
	canonicalWrite(t, binary, "not the recorded build\n", 0o600)

	for name, token := range map[string]string{
		"quote":           `abc" -o /tmp/x "`,
		"backslash":       `abc\`,
		"newline":         "abc\nurl = https://elsewhere.invalid",
		"carriage return": "abc\rdef",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), "bash", "engine-binary.sh", "publish", "amd64", binary)
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + root, "TMPDIR=" + root, "FORGE_CI_PACKAGE_TOKEN=" + token}

			output, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(output), "FORGE_CI_PACKAGE_TOKEN holds a double quote, a backslash or a line break") {
				t.Fatalf("publish did not refuse the token (%v):\n%s", err, output)
			}
		})
	}
}
