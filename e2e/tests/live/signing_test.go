// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// TestSigning_KeylessFulcioVerify exercises keyless OIDC signing against the
// lab Fulcio CA. The release workflows sign with keys, so exercise the CLI
// separately inside the job that receives an OIDC identity.
func TestSigning_KeylessFulcioVerify(t *testing.T) {
	session, drivers := openLabDrivers(t)

	contract, err := labcontract.LoadAccount(session.Account(), session.ContractPath())
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}

	eligible := false
	for _, driver := range drivers {
		ep := endpointOf(t, driver)

		fulcioURL, oidcIssuer, ok := contract.FulcioFor(ep.Name)
		if !ok {
			t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) { t.Skip("no Fulcio issuer in contract") })

			continue
		}

		eligible = true
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			t.Logf("[%s] using Fulcio %s (issuer %s)", driver.Name(), fulcioURL, oidcIssuer)
			layer := publishedLayerFor(t, session, driver)
			root, err := os.ReadFile(requiredEnv(t, "FULCIO_TRUSTED_ROOT"))
			if err != nil {
				t.Fatal(err)
			}
			overlays := map[string]string{"trusted-root.json": string(root), "issuer": oidcIssuer, "fulcio": fulcioURL}
			image := pinnedImage(t, "SIGNER_IMAGE")
			tags := labelsJSON(layer.RunnerTags)
			if driver.Name() == "gitlab" {
				overlays[".gitlab-ci.yml"] = fmt.Sprintf(`include:
  - component: %s/%s/check@%s
    inputs:
      job-name: keyless
      forge-ci-repository: %s
      server-url: %s
      job-image: %s
      runner-tags: %s
      commands: ["bash keyless.sh"]
keyless:
  id_tokens:
    SIGSTORE_ID_TOKEN:
      aud: sigstore
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.OwnerRepo, layer.WebBaseURL, image, tags)
			} else {
				overlays[".forgejo/workflows/keyless.yml"] = fmt.Sprintf(`name: Keyless probe
enable-openid-connect: true
on: [push]
jobs:
  keyless:
    runs-on: %s
    container:
      image: %s
    steps:
      - uses: %s/%s/.forgejo/actions/setup-forge-ci@%s
      - uses: %s/%s/.forgejo/actions/checkout-consumer@%s
        with:
          object-format: sha1
      - run: bash keyless.sh
`, tags, image, layer.WebBaseURL, layer.OwnerRepo, layer.SHA, layer.WebBaseURL, layer.OwnerRepo, layer.SHA)
			}

			identity := requiredEnv(t, "FULCIO_IDENTITY")
			if strings.Count(identity, "{project}") != 1 || !strings.HasPrefix(identity, layer.WebBaseURL+"/{project}/") {
				t.Fatal("expected a certificate identity under the selected forge's /{project}/ path")
			}
			run := live.RunScenario(workContext(t), t, driver, live.Scenario{
				Label:      "sig-" + strings.ToLower(rand.Text()[:12]),
				FixtureDir: fixturePath(t, "keyless"),
				BeforePush: func(_ context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
					t.Helper()
					overlays["identity"] = strings.Replace(identity, "{project}", repo.Owner+"/"+repo.Name, 1)
				},
				Trigger: live.Trigger{
					Kind:       live.TriggerPush,
					Workflow:   "keyless.yml",
					BaseBranch: "main",
					Overlays:   overlays,
					Timeout:    25 * time.Minute,
				},
			})
			verifyJobMarker(t, driver, run, "keyless", "KEYLESS_VERIFIED:"+run.HeadSHA, layer.RunnerTags)
		})
	}
	if !eligible {
		t.Skip("no selected endpoint supports Fulcio")
	}
}

func TestOfflineKeylessJobScope(t *testing.T) {
	const probe = `#!/usr/bin/env bash
set -eu
case "${0##*/}" in
  forge-ci)
    test "$FORGE_CI_COSIGN_TRANSPARENCY" = none
    if [[ $GITLAB_CI == true ]]; then
      [[ $SIGSTORE_ID_TOKEN == gitlab && -z ${ACTIONS_ID_TOKEN_REQUEST_TOKEN+x}${ACTIONS_ID_TOKEN_REQUEST_URL+x} ]]
    else
      [[ -z ${SIGSTORE_ID_TOKEN+x} && $ACTIONS_ID_TOKEN_REQUEST_TOKEN == forgejo && $ACTIONS_ID_TOKEN_REQUEST_URL == request ]]
    fi
    touch signed ;;
  git|cosign)
    [[ -z ${SIGSTORE_ID_TOKEN+x}${ACTIONS_ID_TOKEN_REQUEST_TOKEN+x}${ACTIONS_ID_TOKEN_REQUEST_URL+x} ]]
    if [[ $1 == rev-parse ]]; then echo abc; else test -f signed; echo verified; fi ;;
esac
`
	for _, gitlab := range []string{"true", "false"} {
		dir := t.TempDir()
		for _, name := range []string{"git", "forge-ci", "cosign"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(probe), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"issuer", "fulcio", "identity"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), "bash", fixturePath(t, "keyless/keyless.sh"))
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "GITLAB_CI=" + gitlab, "SIGSTORE_ID_TOKEN=gitlab",
			"ACTIONS_ID_TOKEN_REQUEST_TOKEN=forgejo", "ACTIONS_ID_TOKEN_REQUEST_URL=request"}
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "verified\nKEYLESS_VERIFIED:abc") {
			t.Fatalf("keyless job scope (GITLAB_CI=%s): %v: %s", gitlab, err, out)
		}
	}
}

func signedAssets() []string {
	return []string{"checksums.sha256", "checksums.sha256.sigstore.json", "slsa-provenance.intoto.json", "slsa-provenance.intoto.json.sigstore.json"}
}

func verifySignedRelease(ctx context.Context, t *testing.T, rel live.Release, payload func(string) bool) string {
	t.Helper()

	tmpDir := t.TempDir()
	downloaded := map[string]string{}

	for _, asset := range rel.Assets {
		if !slices.Contains(signedAssets(), asset.Name) {
			continue
		}

		saved, dlErr := live.DownloadReleaseAsset(ctx, suite.session.HTTP(), asset, tmpDir)
		if dlErr != nil {
			t.Fatalf("download %s: %v", asset.Name, dlErr)
		}

		downloaded[asset.Name] = saved
	}

	for _, name := range []string{"checksums.sha256", "slsa-provenance.intoto.json"} {
		err := live.VerifyCosignBlob(ctx, downloaded[name], downloaded[name+".sigstore.json"], requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE"))
		if err != nil {
			t.Fatalf("verify %s: %v", name, err)
		}
	}
	sums, err := os.ReadFile(downloaded["checksums.sha256"])
	if err != nil {
		t.Fatal(err)
	}
	statement, err := os.ReadFile(downloaded["slsa-provenance.intoto.json"])
	if err != nil {
		t.Fatal(err)
	}
	payloadDir := t.TempDir()
	if err := live.VerifySubjects(ctx, suite.session.HTTP(), rel, sums, statement, payloadDir, payload); err != nil {
		t.Fatal(err)
	}
	// Preserve the exact bytes verified above. A subject must not shadow
	// either signed statement or its bundle.
	for name, path := range downloaded {
		if err := os.Link(path, filepath.Join(payloadDir, name)); err != nil {
			t.Fatal(err)
		}
	}

	return payloadDir
}
