// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package git_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/domain/build"
)

func TestPackSourceBundle_PinsCommitAndOmitsWorktree(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	fixtureGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
		body, err := cmd.CombinedOutput()
		require.NoError(t, err, string(body))

		return strings.TrimSpace(string(body))
	}
	fixtureGit("init", "-q")

	write := func(name, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	write("build.txt", "reviewed source")
	write("ignored.txt", "not part of the export")
	write(".gitattributes", "ignored.txt export-ignore\n")
	fixtureGit("add", ".")
	fixtureGit("commit", "-qm", "reviewed")
	reviewed := fixtureGit("rev-parse", "HEAD")

	write("build.txt", "a later commit")
	fixtureGit("commit", "-qam", "later")
	write("build.txt", "dirty worktree")
	write("local-secret", "not tracked")

	repo := &git.Repo{Dir: dir}
	first := filepath.Join(out, "one.tar")
	receipt, err := repo.PackSourceBundle(t.Context(), reviewed, first)
	require.NoError(t, err)
	archive, err := os.ReadFile(first)
	require.NoError(t, err)
	require.Equal(t, reviewed, receipt.Commit)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(archive)), receipt.SHA256)
	require.Equal(t, int64(len(archive)), receipt.Bytes)

	st, err := os.Stat(first)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	reader := tar.NewReader(bytes.NewReader(archive))
	files := map[string]string{}

	for {
		hdr, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err)

		if hdr.Typeflag != tar.TypeReg {
			continue
		}

		data, err := io.ReadAll(reader)
		require.NoError(t, err)

		files[hdr.Name] = string(data)
	}

	require.Equal(t, map[string]string{"source/.gitattributes": "ignored.txt export-ignore\n", "source/build.txt": "reviewed source"}, files)
	checkHostedSourceIntake(t, out, receipt, archive)
	second, err := repo.PackSourceBundle(t.Context(), reviewed, filepath.Join(out, "two.tar"))
	require.NoError(t, err)
	require.Equal(t, receipt.SHA256, second.SHA256)
	_, err = repo.PackSourceBundle(t.Context(), reviewed, first)
	require.ErrorContains(t, err, "without overwriting")
	_, err = repo.PackSourceBundle(t.Context(), "HEAD", filepath.Join(out, "branch.tar"))
	require.ErrorContains(t, err, "full lowercase commit SHA")
	// Gitlinks must be refused rather than silently exported as empty directories.
	fixtureGit("update-index", "--add", "--cacheinfo", "160000,"+reviewed+",third-party")
	fixtureGit("commit", "-qm", "gitlink")

	missing := filepath.Join(out, "refused.tar")
	_, err = repo.PackSourceBundle(t.Context(), fixtureGit("rev-parse", "HEAD"), missing)
	require.ErrorContains(t, err, "links and submodules")
	require.NoFileExists(t, missing)
}

func checkHostedSourceIntake(t *testing.T, dir string, bundle git.SourceBundleReceipt, archive []byte) {
	t.Helper()

	lock := []byte("reviewed toolchain lock\n")
	store := func(name string, body []byte) string {
		t.Helper()

		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, body, 0o600))

		return path
	}
	lockPath := store("lock", lock)
	request := build.HostedMacOSRequest{Recipe: "go", Target: "darwin/arm64", SourceCommit: bundle.Commit, BundleSHA256: bundle.SHA256,
		ToolchainVersion: "1.27.4", ToolchainLockSHA256: fmt.Sprintf("%x", sha256.Sum256(lock)), XcodeBuild: "17B100", MacOSMinimum: "13.0", Binary: "example"}
	writePlan := func(input build.HostedMacOSRequest) (string, string, []byte) {
		t.Helper()

		plan, err := build.PlanHostedMacOS(input)
		require.NoError(t, err)
		body, err := json.Marshal(plan)
		require.NoError(t, err)

		return store("plan-"+plan.SHA256+".json", body), plan.SHA256, body
	}
	planPath, planSHA, planBytes := writePlan(request)
	destination := filepath.Join(dir, "verified")
	plan, err := git.UnpackHostedSource(t.Context(), planPath, planSHA, bundle.Path, lockPath, destination)
	require.NoError(t, err)
	require.Equal(t, bundle.Commit, plan.Request.SourceCommit)

	content, err := os.ReadFile(filepath.Join(destination, "source", "build.txt"))
	require.NoError(t, err)
	require.Equal(t, "reviewed source", string(content))
	_, err = git.UnpackHostedSource(t.Context(), planPath, planSHA, bundle.Path, lockPath, destination)
	require.ErrorContains(t, err, "create new source destination")

	for _, tc := range []struct{ name, plan, sha, archive, lock, expected string }{
		{"wrong-plan-digest", planPath, strings.Repeat("0", 64), bundle.Path, lockPath, "authorized SHA-256"},
		{"changed-command", store("altered.json", bytes.Replace(planBytes, []byte(`"go","build"`), []byte(`"sh","build"`), 1)), planSHA, bundle.Path, lockPath, "canonical recipe"},
		{"changed-lock", planPath, planSHA, bundle.Path, store("changed-lock", []byte("changed")), "toolchain lock SHA-256 mismatch"},
		{"changed-bundle", planPath, planSHA, store("changed.tar", append(bytes.Clone(archive), 0)), lockPath, "source bundle SHA-256 mismatch"},
	} {
		dest := filepath.Join(dir, tc.name)
		_, err := git.UnpackHostedSource(t.Context(), tc.plan, tc.sha, tc.archive, tc.lock, dest)
		require.ErrorContains(t, err, tc.expected)
		require.NoDirExists(t, dest)
	}

	for _, member := range []string{"source/../outside", "source/.GIT/config", "source/.forge-ci-build/build"} {
		var bad bytes.Buffer

		w := tar.NewWriter(&bad)
		require.NoError(t, w.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": bundle.Commit}}))
		require.NoError(t, w.WriteHeader(&tar.Header{Name: "source/", Typeflag: tar.TypeDir, Mode: 0o755}))
		require.NoError(t, w.WriteHeader(&tar.Header{Name: member, Typeflag: tar.TypeReg, Mode: 0o644}))
		require.NoError(t, w.Close())

		request.BundleSHA256 = fmt.Sprintf("%x", sha256.Sum256(bad.Bytes()))
		maliciousPlan, digest, _ := writePlan(request)
		dest := filepath.Join(dir, "refused-source")
		_, err := git.UnpackHostedSource(t.Context(), maliciousPlan, digest, store("bad-"+digest+".tar", bad.Bytes()), lockPath, dest)
		require.Error(t, err)
		require.NoDirExists(t, dest)
	}
}
