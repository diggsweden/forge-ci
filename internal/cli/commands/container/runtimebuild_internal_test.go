// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestRuntimeImagesStageCLI_VerifiesChecksumAndInstallsExecutable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	payload := []byte("#!/bin/sh\necho forge-ci\n")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".engine", "bin"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, ".engine", "bin", "forge-ci-linux-amd64.sha256"),
		[]byte(hexSum+"  bin/forge-ci\n"),
		0o644,
	))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "runtime-cli"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "runtime-cli", "forge-ci-amd64"), payload, 0o600))

	staged := filepath.Join(dir, "cli-prebuilt", "forge-ci")
	require.NoError(t, os.MkdirAll(filepath.Dir(staged), 0o755))
	require.NoError(t, os.WriteFile(staged, []byte("stale"), 0o600))

	err := runtimeImagesCmd().Run(t.Context(), []string{"runtime-images", "stage-cli", "--arch", "amd64"})
	require.NoError(t, err)

	got, err := os.ReadFile(staged)
	require.NoError(t, err)
	require.Equal(t, payload, got)

	info, err := os.Stat(staged)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
}

func TestRuntimeImagesStageCLI_RefusesTamperedBinary(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".engine", "bin"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, ".engine", "bin", "forge-ci-linux-arm64.sha256"),
		[]byte("0000000000000000000000000000000000000000000000000000000000000000  bin/forge-ci\n"),
		0o644,
	))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "runtime-cli"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "runtime-cli", "forge-ci-arm64"), []byte("tampered"), 0o600))

	err := runtimeImagesCmd().Run(t.Context(), []string{"runtime-images", "stage-cli", "--arch", "arm64"})
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(dir, "cli-prebuilt", "forge-ci"))
}

func TestStageExecutableCreatesOnlyMissingDirectories(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	require.NoError(t, os.WriteFile(src, []byte("fixture"), 0o600))

	parent, err := os.Stat(dir)
	require.NoError(t, err)

	dest := filepath.Join(dir, "build", "cli-prebuilt", "forge-ci")
	require.NoError(t, stageExecutableFile(src, dest))

	for _, path := range []string{filepath.Join(dir, "build"), filepath.Dir(dest)} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0o027, "no group writes or access for others")
	}

	// Only the executable is copied into the runtime image, where an
	// arbitrary non-root UID must be able to run it.
	info, err := os.Stat(dest)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	info, err = os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, parent.Mode(), info.Mode())
}

func TestRuntimeImagesPublish_Admission(t *testing.T) {
	args := make([]string, 0, 20)
	args = append(args,
		"runtime-images", "publish",
		"--platform-matrix", `[{"suffix":"amd64"}]`,
		"--image-namespace", "registry.example/acme",
		"--source-sha", "0123456789abcdef0123456789abcdef01234567",
		"--checked-out-sha", "0123456789abcdef0123456789abcdef01234567",
		"--run-id", "10-1",
		"--publication-ref", "refs/heads/main",
		"--target", "base",
	)
	require.ErrorIs(t, runtimeImagesCmd().Run(t.Context(), args), errs.ErrMissingInput)

	// Reject an incomplete cache policy before reading the plan or downloading layouts.
	args = append(args, "--auth-file", "auth.json", "--trivy-cache-dir", "/opt/trivy")
	err := runtimeImagesCmd().Run(t.Context(), args)
	require.ErrorIs(t, err, errs.ErrUsage)
	require.ErrorContains(t, err, "--trivy-db-max-age")
}

func TestRuntimeImagesCmd_ExposesStageBuildPublishVerbs(t *testing.T) {
	t.Parallel()

	group := runtimeImagesCmd()
	for _, verb := range []string{"stage-cli", "build", "publish"} {
		require.NotNil(t, group.Command(verb), "runtime-images must expose %s", verb)
	}
}
