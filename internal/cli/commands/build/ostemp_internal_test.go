// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The command hands the build steps the OS temp directory with its aliases
// resolved, so the steps' link refusals never see a system alias.
func TestOSTempRoot_ResolvesAnAlias(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	actual := filepath.Join(root, "actual")
	require.NoError(t, os.Mkdir(actual, 0o700))

	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(actual, alias))
	t.Setenv("TMPDIR", alias)

	dir, err := osTempRoot()
	require.NoError(t, err)
	require.Equal(t, actual, dir)

	t.Setenv("TMPDIR", filepath.Join(root, "missing"))

	_, err = osTempRoot()
	require.ErrorContains(t, err, "resolve OS temporary directory")
}
