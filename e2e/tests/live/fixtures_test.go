// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func gitlabEngine(layer live.PublishedLayer) string {
	return fmt.Sprintf(`set -euo pipefail
export ENGINE="$CI_PROJECT_DIR/forge-ci"
export SSL_CERT_FILE="${CI_SERVER_TLS_CA_FILE:?}"
curl -fsS --cacert "$SSL_CERT_FILE" -o "$ENGINE" '%s/api/v4/projects/%d/packages/generic/forge-ci/%s/forge-ci-linux-amd64'
printf '%%s  %%s\n' '%s' "$ENGINE" | sha256sum --check --strict
chmod 0500 "$ENGINE"
`, layer.WebBaseURL, layer.Repo.ID, layer.EngineDigest, layer.EngineDigest)
}

func buildLabCLI(t *testing.T) string {
	t.Helper()

	return buildLabCLIContext(workContext(t), t)
}

func buildLabCLIContext(ctx context.Context, t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "forge-ci")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/forge-ci")
	// The lending test copies this same binary into an Alpine worker.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Dir = os.Getenv("FORGE_CI_TEST_SOURCE")
	if !filepath.IsAbs(build.Dir) {
		t.Fatal("set FORGE_CI_TEST_SOURCE to an absolute checkout path")
	}
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v: %s", err, out)
	}

	return binary
}

func fixtureGit(ctx context.Context, t *testing.T, d live.ForgeDriver, dir string) func(...string) string {
	t.Helper()
	ep := endpointOf(t, d)

	return func(args ...string) string {
		t.Helper()
		cmd, err := suite.session.Git(ctx, ep, dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}

		return strings.TrimSpace(string(out))
	}
}

func readFixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

func artifactZip(t *testing.T, files map[string][]byte, prefix string) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for name, data := range files {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: prefix + name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return body.Bytes()
}
