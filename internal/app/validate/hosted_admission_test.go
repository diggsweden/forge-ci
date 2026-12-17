// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate_test

import (
	"io"
	"testing"

	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/output"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/testutil/fakeprovider"
	"github.com/stretchr/testify/require"
)

func TestPrerequisites_HostedSSHAuthorAdmission(t *testing.T) {
	t.Chdir(t.TempDir())

	for _, tc := range []struct {
		name, email string
		ssh, refuse bool
	}{
		{"non-SSH with key present", "*", false, false},
		{"bare email", "release@example.org", true, false},
		{"missing", "", true, true},
		{"wildcard", "*", true, true},
		{"unresolved expression", "${{ vars.EMAIL }}", true, true},
		{"display name", "Release Bot <release@example.org>", true, true},
		{"principal list", "release@example.org,other@example.org", true, true},
		{"newline", "release@example.org\nother@example.org", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := appvalidate.Prerequisites(t.Context(), appvalidate.PrerequisitesDeps{
				GitRepo: stubGit{verifyOK: true, tagSHA: "abc1234"},
				Provider: fakeprovider.New(t).WithPlatform(provider.ForgeGitHub).WithBotPermissions(provider.BotPermissions{
					UserAccessible: true, RepoAccessible: true, BranchesAccessible: true,
				}),
			}, io.Discard, output.Annotator{}, appvalidate.PrerequisitesInput{
				RefType: "tag", Tag: "v1.0.0", Ref: "refs/tags/v1.0.0",
				Repository: "owner/repo", ReleaseToken: "github_pat_inert", ReleaseGPGPublicKey: "owned-test-key",
				RequiresSSHSigning: tc.ssh, HasReleaseSSHSigningKey: true,
				CommitAuthorName: "Release Bot", CommitAuthorEmail: tc.email,
			})

			if tc.refuse {
				require.ErrorIs(t, err, errs.ErrValidation)
				require.ErrorContains(t, err, "release-author")
			} else {
				require.NoError(t, err)
			}

			for _, check := range result.Checks {
				if check.Name != "release-author" {
					continue
				}

				require.Equal(t, !tc.ssh, check.Skipped)

				if tc.refuse {
					require.ErrorContains(t, check.Err, "(bot-email) must be a bare email address")
				} else {
					require.NoError(t, check.Err)
				}

				return
			}

			t.Fatal("missing release-author outcome")
		})
	}
}
