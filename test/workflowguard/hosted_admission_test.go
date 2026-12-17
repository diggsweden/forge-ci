// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrerequisites_HostedSSHSigningAdmission(t *testing.T) {
	t.Parallel()

	// The resolved Git signing method selects the check, independently of
	// artifact signing and whether the caller supplied a key.
	for _, step := range keyfreePrerequisiteSteps(t) {
		if step.ID != "prerequisites" {
			continue
		}

		require.Equal(t, "${{ fromJSON(needs.parse-config.outputs['config-plan-json']).git_signing.method == 'ssh' }}", step.Env["REQUIRES_SSH_SIGNING"])
		require.Equal(t, "${{ secrets.RELEASE_SSH_SIGNING_KEY != '' }}", step.Env["HAS_RELEASE_SSH_SIGNING_KEY"])
		require.Equal(t, "${{ inputs['bot-name'] }}", step.Env["COMMIT_AUTHOR_NAME"])
		require.Equal(t, "${{ inputs['bot-email'] }}", step.Env["COMMIT_AUTHOR_EMAIL"])

		return
	}

	t.Fatal("missing release prerequisites step")
}
