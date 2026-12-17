// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"golang.org/x/crypto/ssh"
)

const (
	cargoCommit  = "feat: Add the minimal signed binary release canary"
	cargoStem    = "e2e-cargo-cli_0.1.0_linux_amd64"
	cargoArchive = cargoStem + ".tar.gz"
	cargoSBOM    = cargoArchive + ".sbom.json"
	cargoBundle  = "e2e-cargo-cli-0.1.0-sboms.tar.gz"
)

// Exercise the fixture's real packaging script and the host's archive reader
// together, without signing credentials or a forge.
func TestOfflineCargoReleaseArchive(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires FORGE_CI_TEST_BINARY and native linux/amd64")
	}
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("requires Cargo")
	}
	if _, err := exec.LookPath("git-chglog"); err != nil {
		t.Skip("requires git-chglog")
	}
	for _, pair := range consumerPairs() {
		t.Run(pair.opts.ObjectFormat, func(t *testing.T) { checkCargoArchive(t, cli, pair.opts.ObjectFormat) })
	}
}

func checkCargoArchive(t *testing.T, cli, format string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixturePath(t, "cargo-cli"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cli, filepath.Join(dir, "forge-ci")); err != nil {
		t.Fatal(err)
	}
	run := func(tool string, args ...string) {
		t.Helper()
		// #nosec G702 -- operator-selected local CLI and the checked-in fixture.
		cmd := exec.CommandContext(workContext(t), tool, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GIT_CONFIG_GLOBAL=/dev/null", "CARGO_NET_OFFLINE=true", "RELEASE_TAG=" + releaseTag}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}
	}
	run("git", "init", "-b", "main", "--object-format="+format)
	run("git", "add", "Cargo.toml", "Cargo.lock", "src", ".chglog", "CHANGELOG.md")
	run("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", cargoCommit)
	run("git", "remote", "add", "origin", dir)
	run("git", "tag", "release-request/"+releaseTag)
	run(cli, "version", "render-changelog", "--changelog-creator", "git-chglog", "--tag", releaseTag,
		"--repository-url", "https://lab.invalid/owner/cargo", "--changelog-config", ".chglog/config.yml", "--commit-body-config", ".chglog/config.yml")
	run(cli, "version", "bump", "--project-type", "cargo", "--version", "0.1.0", "--cargo-lock-offline")
	run(cli, "build", "cargo", "run", "--version", releaseTag, "--platforms", "linux/amd64", "--build-sbom=false")
	read := func(name string) []byte { return readFixtureBytes(t, filepath.Join(dir, "dist", name)) }
	binary := read("linux-amd64/e2e-cargo-cli-linux-amd64")
	run("bash", "pack-release.sh")
	checkCargoNotes(t, string(read("release-notes.md")))
	for _, tc := range []struct {
		archive, member string
		want            []byte
	}{
		{cargoArchive, cargoStem + "/e2e-cargo-cli", binary},
		{cargoBundle, cargoSBOM, read(cargoSBOM)},
	} {
		data := read(tc.archive)
		got, err := archivedFile(data, tc.member, int64(len(tc.want)))
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("%s: expected original member bytes: %v", tc.archive, err)
		}
		if _, err = archivedFile(data, tc.member, int64(len(tc.want)-1)); err == nil {
			t.Fatalf("%s: accepted oversized member", tc.archive)
		}
		if _, err = archivedFile(append(data, data...), tc.member, 32<<20); err == nil {
			t.Fatalf("%s: accepted a second archive", tc.archive)
		}
	}
}

// The request and release compile different strings. A build at the request
// SHA cannot pass just by naming its binary after the release.
func provisionedReleaseSigner(t *testing.T) *live.SSHSigner {
	t.Helper()
	key, _, _, rest, err := ssh.ParseAuthorizedKey(readFixtureBytes(t, requiredEnv(t, "RELEASE_SSH_PUBLIC_KEY_FILE")))
	if err != nil || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("expected one trusted release bot SSH public key")
	}
	const principal = "forge-ci-e2e@example.invalid"

	return &live.SSHSigner{
		Principal: principal, Fingerprint: ssh.FingerprintSHA256(key),
		AllowedSigners: principal + ` namespaces="git" ` + string(ssh.MarshalAuthorizedKey(key)),
	}
}

func verifyCargoRelease(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, payloadDir, dir string) {
	t.Helper()
	git := fixtureGit(ctx, t, d, dir)
	released := run.Release.Commit
	if changed := git("diff", "--name-only", run.HeadSHA, released); changed != "CHANGELOG.md\nCargo.lock\nCargo.toml" {
		t.Fatalf("unexpected Cargo release changes: %s", changed)
	}
	version := strings.TrimPrefix(releaseTag, "v")
	for _, file := range []string{"Cargo.toml", "Cargo.lock"} {
		before := git("show", run.HeadSHA+":"+file)
		want := strings.Replace(before, `version = "0.0.0"`, `version = "`+version+`"`, 1)
		if before == want || git("show", released+":"+file) != want {
			t.Fatalf("%s: expected only the canary version to change", file)
		}
	}
	var binary []byte
	if fj, ok := d.(*live.ForgejoDriver); ok {
		var err error
		if err = fj.VerifyOnlyRelease(ctx, run.Repo, releaseTag); err != nil {
			t.Fatal(err)
		}
		diff := git("diff", "--binary", run.HeadSHA, released, "--", "Cargo.lock", "Cargo.toml")
		signed := checkCargoHandoff(ctx, t, fj, run, diff, git("show", released+":CHANGELOG.md"))
		checkCargoDelivery(ctx, t, run.Release, payloadDir, signed)
		binary, err = archivedFile(signed[cargoArchive], cargoStem+"/e2e-cargo-cli", 32<<20)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		binary = readFixtureBytes(t, filepath.Join(payloadDir, "e2e-cargo-cli"))
	}
	if !bytes.HasPrefix(binary, []byte("\x7fELF")) || !bytes.Contains(binary, []byte("e2e-cargo-cli "+version+"\n")) || bytes.Contains(binary, []byte("e2e-cargo-cli 0.0.0\n")) {
		t.Fatal("authenticated binary does not carry the released Cargo version")
	}
}

func checkCargoHandoff(ctx context.Context, t *testing.T, fj *live.ForgejoDriver, run live.RunResult, diff, changelog string) map[string][]byte {
	t.Helper()
	ids, err := fj.RunArtifacts(ctx, run, "release-changelog", "release-version-rust", "build-dist", "signed-dist")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string, want map[string]int64) map[string][]byte {
		t.Helper()
		body, err := fj.ArtifactZip(ctx, run.Repo, ids[name], 64<<20)
		if err != nil {
			t.Fatal(err)
		}
		files, err := live.ReadArtifactZip(body, "", want, 64<<20)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		return files
	}
	patch := read("release-version-rust", map[string]int64{"version-bump.patch": 1 << 20})
	if strings.TrimSpace(string(patch["version-bump.patch"])) != diff {
		t.Fatal("Rust job patch differs from the published commit")
	}
	rendered := read("release-changelog", map[string]int64{"CHANGELOG.md": 1 << 20, "commit-msg.txt": 1 << 20})
	if strings.TrimSpace(string(rendered["CHANGELOG.md"])) != changelog {
		t.Fatal("rendered changelog differs from the published commit")
	}
	build := map[string]int64{
		cargoArchive: 32 << 20, cargoSBOM: 1 << 20, cargoBundle: 1 << 20,
		"checksums.sha256": 1 << 20, "release-files.json": 1 << 20, "release-notes.md": 1 << 20,
	}
	unsigned := read("build-dist", build)
	final := maps.Clone(build)
	for _, file := range cargoAssets() {
		if final[file] != 0 {
			continue
		}
		final[file] = 1 << 20
	}
	signed := read("signed-dist", final)
	for file, data := range unsigned {
		if file != "release-files.json" && !bytes.Equal(data, signed[file]) {
			t.Errorf("signing changed %s", file)
		}
	}

	return signed
}

func cargoAssets() []string {
	return append(signedAssets(), cargoArchive, cargoArchive+".sigstore.json", cargoBundle, cargoBundle+".sigstore.json")
}

func checkCargoNotes(t *testing.T, notes string) {
	t.Helper()
	if !strings.HasPrefix(notes, "## [0.1.0]") || !strings.Contains(notes, "minimal signed binary release canary") ||
		strings.Contains(notes, "## [Unreleased]") {
		t.Fatal("release notes must contain only the prepared version section")
	}
}

func checkCargoDelivery(ctx context.Context, t *testing.T, rel live.Release, dir string, signed map[string][]byte) {
	t.Helper()
	notes := string(signed["release-notes.md"])
	checkCargoNotes(t, notes)
	if rel.Draft == nil || *rel.Draft || rel.Prerelease == nil || *rel.Prerelease || strings.TrimSpace(rel.Body) != strings.TrimSpace(notes) {
		t.Fatal("expected a stable, published release with the prepared notes")
	}
	// VerifySubjects already matched the checksum and provenance subject sets.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(signedAssets())+2 || len(rel.Assets) != len(cargoAssets()) {
		t.Fatal("expected exactly two signed subjects and eight public assets")
	}
	want := make(map[string]bool)
	for _, name := range cargoAssets() {
		want[name] = true
	}
	for _, asset := range rel.Assets {
		if !want[asset.Name] {
			t.Fatalf("unexpected or repeated release asset %s", asset.Name)
		}
		delete(want, asset.Name)
		if asset.Name == cargoArchive+".sigstore.json" || asset.Name == cargoBundle+".sigstore.json" {
			if _, err = live.DownloadReleaseAsset(ctx, suite.session.HTTP(), asset, dir); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(signed[asset.Name], readFixtureBytes(t, filepath.Join(dir, asset.Name))) {
			t.Fatalf("published %s differs from signed handoff", asset.Name)
		}
	}
	for _, name := range []string{cargoArchive, cargoBundle} {
		path := filepath.Join(dir, name)
		if err = live.VerifyCosignBlob(ctx, path, path+".sigstore.json", requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")); err != nil {
			t.Fatal(err)
		}
	}
	sbom, err := archivedFile(signed[cargoBundle], cargoSBOM, 1<<20)
	if err != nil || !bytes.Equal(sbom, signed[cargoSBOM]) {
		t.Fatalf("SBOM bundle does not contain only the original document: %v", err)
	}
}

// Each canary archive carries one file. Bound the entire expanded stream,
// including headers and padding, and never extract or run downloaded code.
func archivedFile(archive []byte, name string, limit int64) ([]byte, error) {
	stream, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	bounded := &io.LimitedReader{R: stream, N: limit + 64<<10}
	reader := tar.NewReader(bounded)
	var file []byte
	for {
		header, nextErr := reader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, nextErr
		}
		if header.Typeflag == tar.TypeDir && header.Name == cargoStem+"/" && strings.HasPrefix(name, header.Name) {
			continue
		}
		if file != nil || header.Typeflag != tar.TypeReg || header.Name != name || header.Size <= 0 || header.Size > limit {
			return nil, live.ErrVerification
		}
		file, err = io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
	}
	tail, err := io.ReadAll(bounded)
	if err != nil || bounded.N == 0 || file == nil || len(bytes.Trim(tail, "\x00")) != 0 {
		return nil, live.ErrVerification
	}

	return file, nil
}
