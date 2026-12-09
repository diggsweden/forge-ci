// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package setup_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	rootcli "github.com/diggsweden/forge-ci/internal/cli"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

func TestSetupForkCLI_ReportsPlaceholdersAndCommitMismatchWarning(t *testing.T) {
	t.Parallel()

	repo := reporoot.Path(t)
	otherCommit := strings.Repeat("0", 40)

	var output bytes.Buffer

	cmd := rootcli.New(rootcli.BuildInfo{Version: "dev"})
	cmd.Writer, cmd.ErrWriter = &output, &output

	err := cmd.Run(t.Context(), []string{
		"forge-ci", "setup", "fork",
		"--root", repo,
		"--forge", "forgejo",
		"--host", "codefloe.com",
		"--owner", "example",
		"--commit", otherCommit,
		"--force",
		"--dry-run",
	})
	require.NoError(t, err)

	text := output.String()
	require.Contains(t, text, "Warning: --commit 000000000000 differs from HEAD")
	require.Contains(t, text, "Remaining placeholders to fill before running:")
	require.Contains(t, text, ".forgejo/workflows/self-runtime-images.yml: PIN_GO_BUILD_DIGEST")
	require.Contains(t, text, "mise lock")
}
