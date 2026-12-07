// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cienv_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

// The flag value wins, then the runner's job temp dir, both as given; only
// the OS fallback has its aliases resolved, so the steps' link refusals never
// see a system alias.
func TestTempRoot_ValueThenJobTempThenResolvedOSTemp(t *testing.T) {
	env := testenv.New(t)
	root, err := filepath.EvalSymlinks(env.Temp)
	require.NoError(t, err)

	actual := filepath.Join(root, "actual")
	require.NoError(t, os.Mkdir(actual, 0o700))

	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(actual, alias))
	env.Setenv("CI_TEMP_DIR", "")
	env.Setenv("RUNNER_TEMP", "")
	env.Setenv("TMPDIR", alias)

	dir, err := cienv.TempRoot("")
	require.NoError(t, err)
	require.Equal(t, actual, dir)

	env.Setenv("RUNNER_TEMP", alias)

	dir, err = cienv.TempRoot("")
	require.NoError(t, err)
	require.Equal(t, alias, dir)

	dir, err = cienv.TempRoot(filepath.Join(root, "flag"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "flag"), dir)

	env.Setenv("RUNNER_TEMP", "")
	env.Setenv("TMPDIR", filepath.Join(root, "missing"))

	_, err = cienv.TempRoot("")
	require.ErrorContains(t, err, "resolve OS temporary directory")
}
