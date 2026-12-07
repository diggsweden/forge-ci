// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package toolchain

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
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
