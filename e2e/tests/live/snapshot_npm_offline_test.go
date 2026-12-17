// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// Exercise the reader with real workspace packs and the fixture's production
// plan. Only the transport and receipt are synthetic; no npx download is needed.
func TestOfflineSnapshot_NPMFiles(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if _, err := exec.LookPath("npm"); err != nil || binary == "" {
		t.Skip("requires npm and FORGE_CI_TEST_BINARY")
	}
	dir := fixturePath(t, npmSnapshotFixture)
	home := t.TempDir()
	run := func(tool string, args ...string) string {
		t.Helper()
		// #nosec G702 -- operator-selected test CLI or local tools with fixed fixture arguments.
		cmd := exec.CommandContext(workContext(t), tool, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_GLOBAL=/dev/null",
			"FORGE_CI_PROVIDER=gitlab", "npm_config_offline=true", "npm_config_update_notifier=false"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}

		return strings.TrimSpace(string(out))
	}
	run("git", "init", "-b", "development")
	main := readFixtureBytes(t, filepath.Join(dir, "src/index.js"))
	if err := os.WriteFile(filepath.Join(dir, "src/index.js"), npmDevelopmentSource(t, dir), 0o600); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "development")
	head := run("git", "rev-parse", "HEAD")
	epoch, err := strconv.ParseInt(run("git", "show", "-s", "--format=%ct"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	run(binary, "container", "snapshot-images", "plan", "--file", ".forge-ci/service-development.yml",
		"--branch", "development", "--source-sha", head, "--publish-files", "--output", "plan.json", "--runner-input", "runner-tags=[]")
	run("npm", "ci", "--offline", "--no-audit", "--no-fund")
	run("npm", "test")
	run("npm", "run", "build")
	pack := func() []byte {
		t.Helper()
		run("npm", "pack", "--ignore-scripts", "--pack-destination", home)

		return readFixtureBytes(t, filepath.Join(home, npmSnapshotTarball))
	}
	packed := pack()
	receipt := []byte(fmt.Sprintf(`{"version":1,"name":"hello-npm-package","project_type":"npm",
		"signing":"NONE","source_branch":"development","source_sha":%q,"snapshot_version":"0.0.0-snapshot-development-%s",
		"files":[{"mode":"0644","size":%d,"sha256":"%x","path":%q}]}`, head, head[:7], len(packed), sha256.Sum256(packed), npmSnapshotTarball))
	out := live.SnapshotArtifacts{Plan: readFixtureBytes(t, filepath.Join(dir, "plan.json")), Epoch: epoch, Receipts: []byte("[]")}
	files := map[string][]byte{"snapshot-files.json": receipt, npmSnapshotTarball: packed}
	for _, root := range []string{"", npmSnapshotRoot} {
		out.Bundle = artifactZip(t, files, root)
		if err = verifyNPMFiles(t, out, root, head); err != nil {
			t.Fatalf("read workspace at %q: %v", root, err)
		}
	}
	files["snapshot-files.json"] = bytes.Replace(receipt, []byte("NONE"), []byte("sigstore"), 1)
	out.Bundle = artifactZip(t, files, "")
	if verifyNPMFiles(t, out, "", head) == nil {
		t.Fatal("accepted signing on a file snapshot")
	}
	files["snapshot-files.json"] = bytes.Replace(receipt, fmt.Appendf(nil, "%x", sha256.Sum256(packed)), bytes.Repeat([]byte("0"), 64), 1)
	out.Bundle = artifactZip(t, files, "")
	if verifyNPMFiles(t, out, "", head) == nil {
		t.Fatal("accepted a different digest for the same tarball")
	}
	if err = os.WriteFile(filepath.Join(dir, "src/index.js"), main, 0o600); err != nil {
		t.Fatal(err)
	}
	if verifyNPMWorkspace(t, pack()) == nil {
		t.Fatal("accepted the main workspace instead of development")
	}
}
