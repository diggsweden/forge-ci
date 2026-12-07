// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package toolchain

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// The toolchain verbs read HOME at the command, once, and hand the app the
// job user's ~/.local/bin; an unusable HOME is refused there.
func TestLocalBinDir_IsTheJobUsersLocalBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir, err := localBinDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, ".local", "bin"), dir)

	t.Setenv("HOME", "relative/home")

	_, err = localBinDir()
	require.Error(t, err)
}

// `go install` writes to the first GOPATH entry's bin, and to ~/go/bin
// without a GOPATH.
func TestGoInstallDir_FollowsGOPATHThenHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOPATH", "/gopath/a"+string(os.PathListSeparator)+"/gopath/b")

	dir, err := goInstallDir()
	require.NoError(t, err)
	require.Equal(t, "/gopath/a/bin", dir)

	t.Setenv("GOPATH", "")

	dir, err = goInstallDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "go", "bin"), dir)
}

// A job without a home of its own, as on a pool that runs jobs as an
// arbitrary UID with no passwd entry, is refused before mise is set up in
// the filesystem root, and told how to give the job one.
func TestSetupMiseEnv_RefusesAJobWithoutAWritableHome(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may have / as its home")
	}

	t.Setenv("HOME", "/")

	dir := t.TempDir()
	pathFile := filepath.Join(dir, "path")

	err := setupMiseEnvCmd().Run(t.Context(), []string{"setup-mise-env", "--path-file", pathFile, "--env-file", filepath.Join(dir, "env"), "--temp-dir", dir})
	require.ErrorIs(t, err, errs.ErrPrerequisite)
	require.ErrorContains(t, err, "HOME is /")
	require.ErrorContains(t, err, "ENV HOME=")
	require.NoFileExists(t, pathFile, "the path file was written before the refusal")
}
