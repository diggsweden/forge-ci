// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

const nextReleaseTag = "v0.1.1"

func TestGitLabRelease_Consecutive(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, _ string) {
		t.Helper()
		for _, test := range []releaseCase{
			{label: "next-go", fixture: "go-cli", kind: "go"},
			{label: "next-retention", fixture: "go-cli", kind: "go", options: releaseOptions{keepLatest: true}},
			{label: "next-base", fixture: "base-images", kind: "base", verify: verifyBaseGraph},
		} {
			leaf := test.kind
			if test.options.keepLatest {
				leaf = "retention"
			}
			t.Run(liveCase(t, leaf), func(t *testing.T) {
				consecutiveRelease(t, gl, test)
			})
		}
	})
}

func consecutiveRelease(t *testing.T, gl *live.GitLabDriver, test releaseCase) {
	t.Helper()
	ctx := workContext(t)
	first, requester, bot := startConsumerRelease(t, gl, test, live.RepoOpts{})
	if bot == nil {
		bot = provisionedReleaseSigner(t)
	}
	final, before := checkDelivery(t, gl, test, first, bot, releaseTag)
	var cli string
	if test.kind == "go" {
		cli = buildLabCLI(t)
		checkGoHandoffs(t, gl, first, before, cli)
	}
	first.Release.Commit = final
	if err := gl.VerifySingleDelivery(ctx, first, final, releaseTag); err != nil {
		t.Fatal(err)
	}
	original := publishedHashes(t, first.Release, before)
	repo := first.Repo
	var binary live.ReleaseAsset
	if test.options.keepLatest {
		for _, asset := range first.Release.Assets {
			if asset.Name == "e2e-go-cli" {
				binary = asset
			}
		}
		if binary.Name == "" {
			t.Fatal("first release lacks the removable executable")
		}
	}
	dir := t.TempDir()
	git := fixtureGit(ctx, t, gl, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	if git("rev-parse", "HEAD") != final {
		t.Fatal("main moved after the first release")
	}
	request := git("rev-parse", "refs/tags/release-request/"+releaseTag)
	tag := git("rev-parse", "refs/tags/"+releaseTag)
	pr := live.Trigger{Kind: live.TriggerPR, BaseBranch: "main", Branch: "next-release-candidate"}
	git("checkout", "-b", pr.Branch)
	pr.HeadSHA = commitNextCandidate(t, gl, dir, final)
	git("push", "origin", "HEAD:refs/heads/"+pr.Branch)
	if err := gl.OpenNextCandidate(ctx, repo, final, pr); err != nil {
		t.Fatal(err)
	}
	merged, head := mergeReviewed(t, gl, repo, pr)
	nextRequest := pushVersionRequest(t, gl, merged, requester, nextReleaseTag)
	next := lifecycleRun(t, gl, repo, head, live.Trigger{Kind: live.TriggerTag, Tag: "release-request/" + nextReleaseTag, BaseBranch: "main"})
	next.Release = live.VerifyReleaseAssets(ctx, t, gl, repo, nextReleaseTag, signedAssets())
	nextFinal, after := checkDelivery(t, gl, test, next, bot, releaseTag, nextReleaseTag)
	if test.kind == "go" {
		checkGoHandoffs(t, gl, next, after, cli)
	}
	next.Release.Commit = nextFinal
	if err := gl.VerifyConsecutiveDelivery(ctx, first, next); err != nil {
		t.Fatal(err)
	}
	verifyConsecutiveRefs(t, gl, repo, requester, map[string]string{
		"refs/tags/" + releaseTag:                     tag,
		"refs/tags/release-request/" + releaseTag:     request,
		"refs/tags/release-request/" + nextReleaseTag: nextRequest,
		"refs/heads/main":                             nextFinal,
		"refs/heads/" + pr.Branch:                     pr.HeadSHA,
	})
	again := live.VerifyReleaseAssets(ctx, t, gl, repo, releaseTag, signedAssets())
	if test.options.keepLatest {
		// Of the eight verified Go assets only the executable is disposable.
		// Its detached signature and the complete SBOM archive must survive.
		delete(original, binary.Name)
		if err := gl.VerifyUploadRemoved(ctx, repo, binary); err != nil {
			t.Fatal(err)
		}
	}
	if first.Release.Body != again.Body || first.Release.Name != again.Name || !maps.Equal(original, publishedHashes(t, again, t.TempDir())) {
		t.Fatal("second publication changed the first release's files")
	}
	if test.kind == "go" {
		key := requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")
		other := filepath.Join(ephemeralSigningDir(t), "cosign.pub")
		checkChecksumRejections(t, before, key, other)
		checkChecksumRejections(t, after, key, other)
	}
	if test.kind == "base" {
		inventory := readFixtureBytes(t, filepath.Join(before, baseInventory))
		if !bytes.Equal(inventory, readFixtureBytes(t, filepath.Join(after, baseInventory))) {
			t.Fatal("unchanged graph produced a different signed inventory")
		}
		if err := gl.VerifyBaseReuse(ctx, first, next, inventory); err != nil {
			t.Fatal(err)
		}
	}
}

// Exercise the exact checksum and bundle that passed verifySignedRelease.
// Change only the signature bytes, keeping the bundle parseable.
func checkChecksumRejections(t *testing.T, dir, key, other string) {
	t.Helper()
	blob := filepath.Join(dir, "checksums.sha256")
	bundle := blob + ".sigstore.json"
	data := readFixtureBytes(t, bundle)
	var document struct {
		MessageSignature struct {
			Signature []byte `json:"signature"`
		} `json:"messageSignature"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	signature := document.MessageSignature.Signature
	if len(signature) == 0 {
		t.Fatal("missing checksum signature")
	}
	original := base64.StdEncoding.EncodeToString(signature)
	signature[len(signature)-1] ^= 1
	changed := base64.StdEncoding.EncodeToString(signature)
	tmp := t.TempDir()
	modifiedBlob := filepath.Join(tmp, filepath.Base(blob))
	modifiedBundle := filepath.Join(tmp, filepath.Base(bundle))
	if err := os.WriteFile(modifiedBlob, append(readFixtureBytes(t, blob), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modifiedBundle, bytes.Replace(data, []byte(original), []byte(changed), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, blob, bundle, key string }{
		{"changed content", modifiedBlob, bundle, key},
		{"changed signature", blob, modifiedBundle, key},
		{"wrong key", blob, bundle, other},
	} {
		err := live.VerifyCosignBlob(workContext(t), tc.blob, tc.bundle, tc.key)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(err.Error(), "failed to verify signature") {
			t.Fatalf("expected checksum signature rejection for %s, got %v", tc.name, err)
		}
	}
}

func commitNextCandidate(t *testing.T, d live.ForgeDriver, dir, final string) string {
	t.Helper()
	git := fixtureGit(workContext(t), t, d, dir)
	const marker = "next-release-request.txt"
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("release inputs remain unchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", marker)
	git("commit", "-m", "fix: request next release")
	head := git("rev-parse", "HEAD")
	if git("show", "-s", "--format=%P", head) != final {
		t.Fatal("candidate is not based on the first release")
	}

	return head
}

func verifyConsecutiveRefs(t *testing.T, d live.ForgeDriver, repo live.Repo, requester *live.SSHSigner, refs map[string]string) string {
	t.Helper()
	// A fresh clone sees changed or deleted tags that a fetch could hide.
	reader := t.TempDir()
	read := fixtureGit(workContext(t), t, d, reader)
	read("clone", "--mirror", repo.CloneURL, ".")
	for ref, want := range refs {
		if got := read("rev-parse", ref); got != want {
			t.Fatalf("after second release %s = %s, want %s", ref, got, want)
		}
	}
	allowed := filepath.Join(reader, "request-signers")
	if err := os.WriteFile(allowed, []byte(requester.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{releaseTag, nextReleaseTag} {
		read("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", "refs/tags/release-request/"+version)
	}

	return reader
}

func publishedHashes(t *testing.T, release live.Release, dir string) map[string][32]byte {
	t.Helper()
	hashes := make(map[string][32]byte)
	for _, asset := range release.Assets {
		if !filepath.IsLocal(asset.Name) || filepath.Base(asset.Name) != asset.Name || asset.Name == "." {
			t.Fatal("invalid asset name")
		}
		path := filepath.Join(dir, asset.Name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if _, err := live.DownloadReleaseAsset(workContext(t), suite.session.HTTP(), asset, dir); err != nil {
				t.Fatal(err)
			}
		}
		hashes[asset.Name] = sha256.Sum256(readFixtureBytes(t, path))
	}

	return hashes
}
