// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/testutil/cliroot"
	"github.com/diggsweden/forge-ci/internal/testutil/isolatedenv"
)

// The GitHub release job names the tag, the repository, the draft setting
// and the assembly in its step's environment and passes no flag.
func TestValidatePublished_ReadsItsInputFromTheStepEnvironment(t *testing.T) {
	isolatedenv.Isolate(t)

	for _, draft := range []bool{true, false} {
		t.Setenv("RELEASE_TAG", "v1.2.3")
		t.Setenv("REPOSITORY", "owner/app")
		t.Setenv("RELEASE_ASSEMBLY", ".forge-ci/release-assembly.json")

		if draft {
			t.Setenv("RELEASE_DRAFT", "true")
		} else {
			t.Setenv("RELEASE_DRAFT", "false")
		}

		var got apprelease.ValidatePublishedInput

		cmd := validatePublishedCmd()
		cmd.Action = func(_ context.Context, cmd *cli.Command) error {
			got = validatePublishedInput(cmd)

			return nil
		}

		require.NoError(t, cliroot.Run(t.Context(), cmd, []string{"published"}))
		require.Equal(t, apprelease.ValidatePublishedInput{
			Tag: "v1.2.3", Repository: "owner/app", Draft: draft, AssemblyFile: ".forge-ci/release-assembly.json",
			Files: got.Files,
		}, got)
	}
}
