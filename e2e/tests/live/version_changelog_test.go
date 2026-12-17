// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestInRunner_VersionCommitsTheChangelogRelease(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			fj, ok := d.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo runner SSH route")
			}
			layer := publishedLayerFor(t, session, d)
			if layer.SSHBaseURL == "" || layer.SSHHostKeyFingerprint == "" {
				t.Fatal("missing trusted release route")
			}
			signer, err := live.GenerateSSHSigner("version@example.invalid")
			if err != nil {
				t.Fatal(err)
			}
			repo := live.NewScratchRepo(workContext(t), t, fj, "version", live.RepoOpts{})
			if err = fj.InstallVersionKey(workContext(t), repo, signer.PublicKeyLine); err != nil {
				t.Fatal(err)
			}
			if err = fj.ConfigureAuth(workContext(t), repo, map[string]string{"VERSION_KEY": signer.PrivateKeyPEM}, nil); err != nil {
				t.Fatal(err)
			}
			image := live.DefaultGoJobImage
			if os.Getenv("FORGE_CI_E2E_SIGNER_IMAGE") != "" {
				image = pinnedImage(t, "SIGNER_IMAGE")
			}
			trigger := live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "version-probe/preview", Workflow: "preview.yml",
				Overlays: map[string]string{
					"CHANGELOG.md":                    "# Changelog\n",
					".forge-ci/allowed_signers":       signer.AllowedSigners,
					".forgejo/workflows/preview.yml":  versionWorkflow(layer, repo, image, "preview", versionPreview),
					".forgejo/workflows/version.yml":  versionWorkflow(layer, repo, image, "start", versionRelease),
					".forgejo/workflows/retry.yml":    versionWorkflow(layer, repo, image, "retry", versionRetry),
					".forgejo/workflows/conflict.yml": versionWorkflow(layer, repo, image, "conflict", versionConflict),
				}}
			trigger.HeadSHA, err = fj.PushTree(workContext(t), repo, t.TempDir(), trigger)
			if err != nil {
				t.Fatal(err)
			}
			checkVersionRun(t, fj, repo, trigger, signer, layer.RunnerTags)

			// Inspect the forge before the real job can mask a dry-run write.
			dir := t.TempDir()
			git := fixtureGit(workContext(t), t, d, dir)
			git("clone", "--mirror", repo.CloneURL, ".")
			if git("for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags") != "refs/heads/main\nrefs/tags/version-probe/preview" ||
				git("rev-parse", "refs/heads/main") != trigger.HeadSHA || git("rev-parse", "refs/tags/version-probe/preview^{commit}") != trigger.HeadSHA {
				t.Fatal("preview changed remote history")
			}
			trigger.Tag, trigger.Workflow = "version-probe/start", "version.yml"
			preview := git("rev-parse", "refs/tags/version-probe/preview")
			git("tag", "-a", trigger.Tag, "-m", "Release v0.1.0", trigger.HeadSHA)
			start := git("rev-parse", "refs/tags/"+trigger.Tag)
			git("push", repo.CloneURL, "refs/tags/"+trigger.Tag)
			checkVersionRun(t, fj, repo, trigger, signer, layer.RunnerTags)
			git("fetch", "--prune", "origin")
			if git("rev-parse", "refs/tags/version-probe/preview") != preview || git("rev-parse", "refs/tags/"+trigger.Tag) != start {
				t.Fatal("release replaced a trigger tag object")
			}
			checkVersionMirror(workContext(t), t, dir, trigger.HeadSHA, signer)

			// Start each retry from the signed release, with a fresh runner checkout.
			trigger.HeadSHA = git("rev-parse", "refs/heads/main")
			for _, name := range []string{"conflict", "retry"} {
				trigger.Tag, trigger.Workflow = "version-probe/"+name, name+".yml"
				git("tag", "-a", trigger.Tag, "-m", name, trigger.HeadSHA)
				want := git("for-each-ref", "--format=%(objectname)%09%(refname)", "refs/heads", "refs/tags")
				git("push", repo.CloneURL, "refs/tags/"+trigger.Tag)
				checkVersionRun(t, fj, repo, trigger, signer, layer.RunnerTags)
				if got := git("ls-remote", "--refs", "--sort=refname", repo.CloneURL, "refs/heads/*", "refs/tags/*"); got != want {
					t.Fatalf("%s changed remote branch or tag objects", name)
				}
			}
		})
	}
}

func checkVersionRun(t *testing.T, fj *live.ForgejoDriver, repo live.Repo, trigger live.Trigger, signer *live.SSHSigner, labels []string) {
	t.Helper()
	run, err := fj.WaitForRun(workContext(t), repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s commit=%s run=%s %s", trigger.Workflow, trigger.HeadSHA, run.ID, run.WebURL)
	if !run.Succeeded() {
		// Only report known diagnostics, never the trace or its arguments.
		for _, marker := range []string{
			"checkout complete", "cannot run as UID", "scan SSH host key", "host key fingerprint",
			"preflight release tag", "signed commit:", "push main:", "create tag:",
			"[dry-run] would checkout", "prerequisite", "validation failed",
			"does not have a valid configured signature", "exact local tag object is unavailable",
			"tag-release: check release tag", "tag-release: check local tag", "tag-release: remote tag",
			"commit-changelog: checkout", "CHANGELOG.md unchanged", "rerun is a no-op",
			"version conflict refused", "version retry started",
		} {
			if strings.Contains(run.Details, marker) {
				t.Log(marker)
			}
		}
		t.Fatalf("%s: %s", trigger.Workflow, run.Status)
	}
	run.Repo = repo
	trace, err := fj.SingleJobLog(workContext(t), run, "version", labels...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(trace, "version checks complete") {
		t.Fatal("incomplete version job log")
	}
	for line := range strings.Lines(signer.PrivateKeyPEM) {
		if value := strings.TrimSpace(line); value != "" && exposesToken(trace, "", value) {
			t.Fatal("version job disclosed a signing key line")
		}
	}
}

func versionWorkflow(layer live.PublishedLayer, repo live.Repo, image, tag, script string) string {
	return fmt.Sprintf(`on:
  push:
    tags: ['version-probe/%s']
jobs:
  version:
    env:
      FORGE_CI_PROVIDER: forgejo
      CHECKOUT_REF: ${{ forgejo.sha }}
    runs-on: %s
    container:
      image: %s
    steps:
      - uses: %s/%s/.forgejo/actions/setup-forge-ci@%s
      - shell: bash
        env:
          FORGEJO_TOKEN: ${{ forgejo.token }}
        run: |
          set -euo pipefail
          forge-ci platform checkout --fetch-all-refs
          git -c core.hooksPath=/dev/null checkout -B main "$CHECKOUT_REF"
          printf 'checkout %%s\n' complete
      - shell: bash
        env:
          SSH_SIGNING_KEY: ${{ secrets.VERSION_KEY }}
          RELEASE_GIT_URL: %s/%s/%s.git
          RELEASE_GIT_HOST_KEY_FINGERPRINT: %s
        run: |
          %s
`, tag, labelsJSON(layer.RunnerTags), image, layer.WebBaseURL, layer.OwnerRepo, layer.SHA, layer.SSHBaseURL, repo.Owner, repo.Name, layer.SSHHostKeyFingerprint, strings.ReplaceAll(versionScript+script, "\n", "\n          "))
}

const versionScript = `set -euo pipefail
HOME=$(mktemp -d)
export HOME
trap 'rm -rf -- "$HOME"' EXIT
test "$(git rev-parse HEAD)" = "$CHECKOUT_REF"
printf '# Changelog\n\n## v0.1.0\n' > CHANGELOG.md
printf 'chore(release): bump to v0.1.0\n\nRelease notes are in CHANGELOG.md.\n' > commit-msg.txt
echo unrelated > unrelated.txt
release() {
  forge-ci version commit-changelog-release --tag v0.1.0 --branch main \
    --repository "$GITHUB_REPOSITORY" --author-name "Version Probe" \
    --author-email version@example.invalid "$@"
}
`

const versionPreview = `release --dry-run 2>&1 | tee preview.log
grep -Fq '[dry-run] would push main to origin (no force)' preview.log
grep -Fq '[dry-run] would push tag v0.1.0 to origin (no force)' preview.log
test "$(git rev-parse HEAD)" = "$CHECKOUT_REF"
test -z "$(git tag --list v0.1.0)"
test -s commit-msg.txt
printf '%s %s\n' 'version checks' complete`

const versionRetry = `git config gpg.format ssh
git config gpg.ssh.allowedSignersFile "$PWD/.forge-ci/allowed_signers"
printf 'version retry %s\n' started
release 2>&1 | tee retry.log
grep -Fq 'CHANGELOG.md unchanged, skipping commit' retry.log
grep -Fq "Release tag v0.1.0 already exists at $CHECKOUT_REF; rerun is a no-op" retry.log
test "$(git rev-parse HEAD)" = "$CHECKOUT_REF"
printf '%s %s\n' 'version checks' complete`

const versionConflict = `echo 'Changed after publication' >> CHANGELOG.md
if release >conflict.log 2>&1; then exit 1; fi
grep -Fq 'release tag already exists; recover it before making another release commit' conflict.log
printf 'version conflict %s\n' refused
test "$(git rev-parse HEAD)" = "$CHECKOUT_REF"
test ! -e commit-msg.txt
printf '%s %s\n' 'version checks' complete`

const versionRelease = `release
test ! -e commit-msg.txt
test -s unrelated.txt
mkdir bump
printf 'org.gradle.caching=true\nversion=0.0.1\n' > bump/gradle.properties
forge-ci version bump --project-type gradle --version 0.1.0 --working-dir bump
printf 'org.gradle.caching=true\nversion=0.1.0\n' | cmp - bump/gradle.properties
printf '%s %s\n' 'version checks' complete`

func checkVersionMirror(ctx context.Context, t *testing.T, dir, head string, signer *live.SSHSigner) {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}

		return strings.TrimSpace(string(out))
	}
	main := git("rev-parse", "refs/heads/main")
	if git("for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags") != "refs/heads/main\nrefs/tags/v0.1.0\nrefs/tags/version-probe/preview\nrefs/tags/version-probe/start" || git("rev-parse", "refs/tags/version-probe/start^{commit}") != head || git("rev-parse", "refs/tags/version-probe/preview^{commit}") != head {
		t.Fatal("unexpected branch, tag or moved release trigger")
	}
	if git("rev-parse", "refs/tags/v0.1.0^{commit}") != main || git("show", "-s", "--format=%P", main) != head {
		t.Fatal("expected exactly one release commit on main and the tag")
	}
	if git("diff-tree", "--no-commit-id", "--name-only", "-r", head, main) != "CHANGELOG.md" || git("show", main+":CHANGELOG.md") != "# Changelog\n\n## v0.1.0" {
		t.Fatal("wrong release tree")
	}
	const identity = "Version Probe <version@example.invalid>"
	const message = "chore(release): bump to v0.1.0\n\nRelease notes are in CHANGELOG.md.\n\nSigned-off-by: " + identity
	if git("show", "-s", "--format=%B", main) != message || git("show", "-s", "--format=%an <%ae>|%cn <%ce>", main) != identity+"|"+identity {
		t.Fatal("wrong release message or author")
	}
	checkReleaseSigner(ctx, t, dir, main, "refs/tags/v0.1.0", signer)
}

// Keep the principal unchanged so the negative control tests the key alone.
func checkReleaseSigner(ctx context.Context, t *testing.T, dir, commit, tag string, signer *live.SSHSigner) {
	t.Helper()
	foreign, err := live.GenerateSSHSigner(signer.Principal)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(key *live.SSHSigner, args ...string) (string, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "allowed_signers")
		if writeErr := os.WriteFile(path, []byte(key.AllowedSigners), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile=" + path}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
		out, runErr := cmd.CombinedOutput()

		return strings.TrimSpace(string(out)), runErr
	}
	if got, logErr := verify(signer, "log", "-1", "--format=%G?|%GK", commit); logErr != nil || got != "G|"+signer.Fingerprint {
		t.Fatalf("release commit signer: got %q, want %s: %v", got, signer.Fingerprint, logErr)
	}
	for verb, ref := range map[string]string{"verify-commit": commit, "verify-tag": tag} {
		if out, verifyErr := verify(signer, verb, ref); verifyErr != nil {
			t.Fatalf("%s with release key: %v: %s", verb, verifyErr, out)
		}
		out, rejectErr := verify(foreign, verb, ref)
		var exit *exec.ExitError
		if !errors.As(rejectErr, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "No principal matched") {
			t.Fatalf("%s: expected refusal of foreign key, got %v: %s", verb, rejectErr, out)
		}
	}
}

func TestOfflineSignedVersionHistory(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	dir := t.TempDir()
	signer, err := live.GenerateSSHSigner("version@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "signing-key")
	if err = os.WriteFile(key, []byte(signer.PrivateKeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(workContext(t), "bash", "-c", `set -euo pipefail
git init -q -b main
git config user.name "Version Probe"
git config user.email version@example.invalid
git config gpg.format ssh
git config user.signingKey "$1"
echo '# Changelog' > CHANGELOG.md
git add CHANGELOG.md
git commit -qm seed
git tag version-probe/preview
git tag version-probe/start
git rev-parse HEAD
printf '\n## v0.1.0\n' >> CHANGELOG.md
git commit -qasS -m 'chore(release): bump to v0.1.0' -m 'Release notes are in CHANGELOG.md.'
git tag -s v0.1.0 -m release`, "fixture", key)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	checkVersionMirror(workContext(t), t, dir, strings.TrimSpace(string(out)), signer)
}
