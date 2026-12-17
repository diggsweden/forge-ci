// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package doctor_test

import (
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/app/doctor"
)

func TestSetup_GitHubSigningWorkflowSelection(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	const caller = `jobs:
  release:
    uses: owner/engine/.github/workflows/release-orchestrator.yml@` + setupCommit + `
    secrets:
      RELEASE_SSH_SIGNING_KEY: ${{ secrets.BOT_KEY }}
`

	setupFile(t, root, ".forge-ci/artifacts.yml", "artifacts:\n  - name: app\n    project-type: meta\nsign:\n  method: sigstore\ngit-signing:\n  method: ssh\n")
	setupFile(t, root, ".github/workflows/stable.yaml", caller)
	setupFile(t, root, ".github/workflows/release-workflow.yml", "jobs: {}\n")
	setupFile(t, root, ".github/workflows/sub/release.yml", caller)
	setupFile(t, root, ".github/workflows/release.sh", caller)
	setupFile(t, root, ".github/release.yml", caller)

	report := doctor.Requirements(root, "owner/engine", setupCommit)
	if len(report.Calls) != 1 || !strings.Contains(report.Calls[0].Location, ".github/workflows/stable.yaml") {
		t.Fatalf("expected only the top-level YAML release caller: %+v", report.Calls)
	}

	if got := setupItem(t, report, "RELEASE_SSH_SIGNING_KEY").Source; got != "secrets.BOT_KEY" {
		t.Fatalf("SSH signing source = %q", got)
	}
}

func TestSetup_GitHubSigningAliasesRequireReview(t *testing.T) {
	t.Parallel()

	// Static setup advice cannot claim partial coverage of a caller, even
	// when an alias would resolve to a valid signing identity.
	const (
		job     = `    uses: owner/engine/.github/workflows/release-orchestrator.yml@` + setupCommit + "\n"
		caller  = "jobs:\n  release:\n" + job
		mapping = "    secrets:\n      RELEASE_SSH_SIGNING_KEY: ${{ secrets.BOT_KEY }}\n"
	)

	for _, tc := range []struct{ name, body string }{
		{"secrets map", "keys: &keys {RELEASE_SSH_SIGNING_KEY: '${{ secrets.BOT_KEY }}'}\n" + caller + "    secrets: *keys\n"},
		{"secret value", "key: &key ${{ secrets.BOT_KEY }}\n" + caller + "    secrets:\n      RELEASE_SSH_SIGNING_KEY: *key\n"},
		{"principal", "email: &email release@example.org\n" + caller + mapping + "    with:\n      bot-email: *email\n"},
		{"with map", "identity: &identity {bot-email: '*'}\n" + caller + mapping + "    with: *identity\n"},
		{"job", "jobs:\n  first: &signing\n" + job + mapping + "  second: *signing\n"},
		{"cyclic secrets", caller + "    secrets: &keys\n      RELEASE_SSH_SIGNING_KEY: *keys\n"},
		{"cyclic identity", caller + mapping + "    with: &identity\n      bot-email: *identity\n"},
		{"undefined", caller + "    secrets: *missing\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			setupFile(t, root, ".github/workflows/stable.yaml", tc.body)

			report := doctor.Requirements(root, "owner/engine", setupCommit)
			if report.Complete || len(report.Calls) != 0 ||
				!strings.Contains(strings.Join(report.Unknowns, "\n"), `".github/workflows/stable.yaml": malformed YAML or unsupported aliases`) {
				t.Fatalf("expected unsupported caller diagnostic without inferred requirements: %+v", report)
			}
		})
	}
}
