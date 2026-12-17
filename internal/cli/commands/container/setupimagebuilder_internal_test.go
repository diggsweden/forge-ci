// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestSetupImageBuilderLayeredStorageIsOptIn(t *testing.T) {
	t.Parallel()

	for _, strict := range []bool{false, true} {
		cmd := setupImageBuilderCmd()
		cmd.Action = func(_ context.Context, cmd *cli.Command) error {
			in, err := setupBuildahInput(cmd)
			require.NoError(t, err)
			require.Equal(t, strict, in.RequireLayeredStorage)

			return nil
		}

		args := []string{cmd.Name, "--temp-dir", t.TempDir()}
		if strict {
			args = append(args, "--require-layered-storage")
		}

		require.NoError(t, cmd.Run(t.Context(), args))
	}
}
