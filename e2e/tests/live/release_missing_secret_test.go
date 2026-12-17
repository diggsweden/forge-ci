// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestForgejoLayer_PrepareReleaseStopsOnAMissingSecret(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo workflow_call")
			}
			layer := publishedLayerFor(t, session, d)
			for _, visibility := range []string{"public", "private"} {
				t.Run(liveCase(t, visibility), func(t *testing.T) {
					checkMissingSecret(t, d, layer, visibility == "private")
				})
			}
		})
	}
}

func checkMissingSecret(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, private bool) {
	t.Helper()
	body := fmt.Sprintf(missingSecretWorkflow, layer.OwnerRepo, layer.SHA, labelsJSON(layer.RunnerTags), pinnedImage(t, "GO_IMAGE"))
	run := runUnpublished(t, d, live.Scenario{
		Label: "secret-check", FixtureDir: t.TempDir(), RepoOpts: live.RepoOpts{Private: private},
		Trigger: live.Trigger{
			Kind: live.TriggerPush, Workflow: "missing-secret.yml", BaseBranch: "main", Timeout: 5 * time.Minute,
			Overlays: map[string]string{".forgejo/workflows/missing-secret.yml": body},
		},
		RejectionReason: "ERROR: missing required secrets:",
	})
	if err := d.VerifyMissingSecret(workContext(t), run.Repo, run, layer.RunnerTags); err != nil {
		t.Fatal(err)
	}
}

// #nosec G101 -- all supplied values are inert markers checked for log leakage.
const missingSecretWorkflow = `name: Missing registry credential
on:
  push:
    branches: [main]
jobs:
  prepare-release-missing-secret:
    uses: %[1]s/.forgejo/workflows/prepare-release.yml@%[2]s
    with:
      runs-on: '%[3]s'
      forge-ci-repository: %[1]s
      forge-ci-sha: %[2]s
      signer-image: %[4]s
      bot-name: Layer acceptance
      bot-email: layer-acceptance@invalid.example
      publish-containers: "true"
      sign-distro-packages: "true"
      release-git-url: ssh://git@acceptance.invalid:2222/acceptance/not-used.git
      release-git-host-key-fingerprint: SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA
    secrets:
      RELEASE_SSH_SIGNING_KEY: acceptance-present-not-a-credential
      RELEASE_COSIGN_PRIVATE_KEY: acceptance-present-not-a-credential
      RELEASE_COSIGN_PASSPHRASE: acceptance-present-not-a-credential
      RELEASE_GPG_PRIVATE_KEY: acceptance-present-not-a-credential
      RELEASE_GPG_FINGERPRINT: acceptance-present-not-a-credential
      RELEASE_GPG_PASSPHRASE: acceptance-present-not-a-credential
      RELEASE_TOKEN: acceptance-present-not-a-credential
`
