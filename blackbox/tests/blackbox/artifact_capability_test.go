// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSARIFUpload_UnsupportedNotice(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "findings.sarif")
	if err := os.WriteFile(file, []byte(`{"version":"2.1.0","runs":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, forge := range []string{"forgejo", "gitlab"} {
		t.Run(forge, func(t *testing.T) {
			_, stderr, code := run(t, runOpts{env: map[string]string{"FORGE_CI_PROVIDER": forge}}, "security", "upload-sarif", "--sarif-file", file, "--repository", "fixture/example")
			if code != 0 {
				t.Fatalf("expected graceful degradation, got %d: %s", code, stderr)
			}
			for _, want := range []string{"SARIF upload skipped", `platform "` + forge + `"`, "unsupported on this platform"} {
				assertContains(t, "degradation notice", stderr, want)
			}
		})
	}
}

// A permanent capability refusal must not look like missing runner context,
// or like an unavailable service that a pipeline should retry.
func TestArtifactUpload_ProviderBoundary(t *testing.T) {
	t.Parallel()

	dir := writeDigestTree(t, map[string]string{"report.txt": "fixture\n"})
	for _, tc := range []struct {
		forge      string
		exit       int
		diagnostic string
	}{
		{"gitlab", 78, `not supported on platform "gitlab"`},
		{"forgejo", 2, "FORGEJO_RUN_ID/GITHUB_RUN_ID is required"},
	} {
		t.Run(tc.forge, func(t *testing.T) {
			_, stderr, code := run(t, runOpts{env: map[string]string{"FORGE_CI_PROVIDER": tc.forge}}, "artifact", "upload", "--name", "control", "--dir", dir)
			if code != tc.exit || !strings.Contains(stderr, tc.diagnostic) {
				t.Fatalf("exit %d, want %d with %q: %s", code, tc.exit, tc.diagnostic, stderr)
			}
		})
	}
}
