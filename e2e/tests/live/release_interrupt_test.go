// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestGitLabRelease_InterruptedGoCLI(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, driver *live.GitLabDriver, _ string) {
		t.Helper()
		if os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "1" {
			t.Fatal("interrupted release requires disposable GitLab release keys")
		}
		ctx, cancel := context.WithTimeout(workContext(t), 30*time.Minute)
		defer cancel()
		requester, err := live.GenerateSSHSigner("requester@example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		files := buildLabOverlays(t, suite.session, driver, "go", "e2e-go-cli", requester.AllowedSigners)
		setup, bot := setupRelease(t, driver, "go", "e2e-go-cli", files)
		// The family job exits before this point. Only the collection job
		// waits, after declaring the real Go files but before handing them on.
		files[".forge-ci/build-release.sh"] += `
if [[ -z "${FIXTURE_RETRY_OF:-}" ]]; then
  printf '\nFILES_READY:%s:%s:END\n' "$CI_COMMIT_SHA" "$CI_JOB_ID"
  sleep 300
  exit 1
fi
printf '\nFILES_RETRIED:%s:%s:%s:END\n' "$CI_COMMIT_SHA" "$FIXTURE_RETRY_OF" "$CI_JOB_ID"
`
		repo := live.NewScratchRepo(ctx, t, driver, "rel-interrupt", live.RepoOpts{})
		setup(ctx, t, driver, &repo)
		trigger := live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "release-request/" + releaseTag,
			SigningKeyPEM: requester.PrivateKeyPEM, Overlays: files}
		trigger.HeadSHA, err = driver.PushTree(ctx, repo, fixturePath(t, "go-cli"), trigger)
		if err != nil {
			t.Fatal(err)
		}
		stop, err := driver.InterruptGoRelease(ctx, repo, trigger)
		if err != nil {
			t.Fatal(err)
		}
		result := stop.Parent
		t.Logf("request=%s parent=%s child=%d canceled job=%d", result.HeadSHA, result.ID, stop.Child, stop.Job)
		refs := captureInterruptedRefs(t, ctx, driver, result, requester, bot)

		retry, err := driver.RetryGoRelease(ctx, stop)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("retried job=%d", retry)
		result.Release = live.VerifyReleaseAssets(ctx, t, driver, repo, releaseTag, signedAssets())
		final := checkConsumerRelease(t, driver, releaseCase{kind: "go", fixture: "go-cli"}, result, bot)
		refs.checkRetry(t, final)
		if err := driver.VerifyReleaseRetryHistory(ctx, stop, final, releaseTag); err != nil {
			t.Fatal(err)
		}
	})
}

type interruptedRefs struct {
	git            func(...string) string
	prepared, refs string
}

func captureInterruptedRefs(t *testing.T, ctx context.Context, d *live.GitLabDriver, run live.RunResult, requester, bot *live.SSHSigner) interruptedRefs {
	t.Helper()
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	prepared := cloneDeliveryRefs(t, git, run, []string{releaseTag})
	checkReleaseSigner(ctx, t, dir, prepared, "refs/tags/"+releaseTag, bot)
	allowed := filepath.Join(dir, "request-signers")
	if err := os.WriteFile(allowed, []byte(requester.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", "refs/tags/release-request/"+releaseTag)
	if git("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/main" {
		t.Fatal("expected only the prepared main branch")
	}

	return interruptedRefs{git: git, prepared: prepared, refs: git("show-ref", "--heads", "--tags")}
}

func (before interruptedRefs) checkRetry(t *testing.T, final string) {
	t.Helper()
	before.git("fetch", "--prune", "origin")
	if final != before.prepared || before.git("show-ref", "--heads", "--tags") != before.refs {
		t.Fatal("retry changed the prepared release or signed request")
	}
}
