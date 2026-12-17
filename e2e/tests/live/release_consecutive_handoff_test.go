// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func checkGoHandoffs(t *testing.T, gl *live.GitLabDriver, run live.RunResult, published, cli string) {
	t.Helper()
	build, sign, err := gl.GoReleaseArchives(workContext(t), run)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyGoHandoffs(t, cli, run, published, build, sign); err != nil {
		t.Fatalf("%s handoff: %v", run.Release.TagName, err)
	}
}

func handoffCLI(t *testing.T, cli, dir string, args ...string) []byte {
	t.Helper()
	// #nosec G702 -- local test binary, never an executable from the archive.
	cmd := exec.CommandContext(workContext(t), cli, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v: %s", args, err, stderr.String())
	}

	return out
}

// Recreate the fixture's declaration, then finalize it with the independently
// verified public files. No image publisher rewrites this Go release's SBOM.
func verifyGoHandoffs(t *testing.T, cli string, run live.RunResult, published string, build, sign []byte) error {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "dist/bin"), 0o700); err != nil {
		return err
	}
	const binary = "dist/bin/e2e-go-cli"
	const sbom = "dist/build.cdx.json"
	const notes = "dist/release-notes.md"
	const manifest = "dist/release-files.json"
	bundle := "dist/" + run.Repo.Name + "-" + strings.TrimPrefix(run.Release.TagName, "v") + "-sboms.tar.gz"
	paths := []string{binary, sbom, notes, manifest, bundle, "dist/checksums.sha256"}
	unsigned, buildErr := goHandoffFiles(build, "_release-build/", paths)
	if buildErr != nil {
		return buildErr
	}
	for _, path := range []string{binary, sbom, notes} {
		if err := os.WriteFile(filepath.Join(dir, path), unsigned[path], 0o600); err != nil {
			return err
		}
	}
	handoffCLI(t, cli, dir, "release", "files", "declare", "--tag", run.Release.TagName,
		"--repository", run.Repo.Owner+"/"+run.Repo.Name, "--asset", binary, "--sbom", sbom)
	check := func(files map[string][]byte, paths []string) error {
		t.Helper()
		for _, path := range paths {
			if !bytes.Equal(files[path], readFixtureBytes(t, filepath.Join(dir, path))) {
				return fmt.Errorf("unexpected handoff bytes for %s: %w", path, live.ErrVerification)
			}
		}

		digest := handoffCLI(t, cli, dir, "release", "dist-digest", "--manifest-root", ".")
		if !bytes.Equal(files["digest"], digest) {
			return fmt.Errorf("incorrect dist digest: %w", live.ErrVerification)
		}

		return nil
	}
	if err := check(unsigned, paths); err != nil {
		return fmt.Errorf("build: %w", err)
	}
	handoffCLI(t, cli, dir, "release", "files", "validate", "--unsigned")
	handoffCLI(t, cli, dir, "release", "files", "validate-checksums")
	for _, path := range []string{binary, bundle, "dist/checksums.sha256"} {
		if !bytes.Equal(unsigned[path], readFixtureBytes(t, filepath.Join(published, filepath.Base(path)))) {
			return fmt.Errorf("published %s differs from build: %w", path, live.ErrVerification)
		}
	}
	const provenance = "dist/slsa-provenance.intoto.json"
	for _, path := range []string{provenance, provenance + ".sigstore.json", binary + ".sigstore.json",
		bundle + ".sigstore.json", "dist/checksums.sha256.sigstore.json"} {
		paths = append(paths, path)
		if err := os.Link(filepath.Join(published, filepath.Base(path)), filepath.Join(dir, path)); err != nil {
			return err
		}
	}
	signed, err := goHandoffFiles(sign, "_release-sign/", paths)
	if err != nil {
		return err
	}
	handoffCLI(t, cli, dir, "release", "files", "manifest")
	handoffCLI(t, cli, dir, "release", "files", "validate")
	handoffCLI(t, cli, dir, "release", "files", "validate-checksums")
	if err := check(signed, paths); err != nil {
		return fmt.Errorf("signer: %w", err)
	}
	if strings.TrimSpace(run.Release.Body) != strings.TrimSpace(string(signed[notes])) {
		return fmt.Errorf("published release body differs from signer notes: %w", live.ErrVerification)
	}

	return nil
}

func goHandoffFiles(body []byte, prefix string, paths []string) (map[string][]byte, error) {
	want := map[string]int64{prefix + "digest": 128}
	for _, path := range paths {
		want[prefix+path] = 32 << 20
	}
	files, err := live.ReadArtifactZip(body, "", want, 64<<20)
	if err != nil {
		return nil, err
	}
	result := make(map[string][]byte, len(files))
	for name, data := range files {
		result[strings.TrimPrefix(name, prefix)] = data
	}

	return result, nil
}

func TestOfflineConsecutiveRelease_GoHandoffs(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	dir, published := t.TempDir(), t.TempDir()
	run := live.RunResult{Repo: live.Repo{Owner: "lab", Name: "demo"}, Release: live.Release{TagName: releaseTag, Body: "notes"}}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() map[string][]byte {
		t.Helper()
		files := map[string][]byte{"digest": handoffCLI(t, cli, dir, "release", "dist-digest", "--manifest-root", ".")}
		err := fs.WalkDir(os.DirFS(dir), "dist", func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				files[path] = readFixtureBytes(t, filepath.Join(dir, path))
			}

			return err
		})
		if err != nil {
			t.Fatal(err)
		}

		return files
	}
	if err := os.MkdirAll(filepath.Join(dir, "dist/bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("dist/bin/e2e-go-cli", "go executable")
	write("dist/build.cdx.json", `{"bomFormat":"CycloneDX","specVersion":"1.5","version":1}`)
	write("dist/release-notes.md", "notes\n")
	handoffCLI(t, cli, dir, "release", "files", "declare", "--tag", releaseTag, "--repository", "lab/demo", "--asset", "dist/bin/*", "--sbom", "dist/build.cdx.json")
	unsigned := snapshot()
	build := artifactZip(t, unsigned, "_release-build/")
	write("dist/slsa-provenance.intoto.json", "{}")
	for _, path := range []string{"dist/bin/e2e-go-cli", "dist/demo-0.1.0-sboms.tar.gz", "dist/checksums.sha256", "dist/slsa-provenance.intoto.json"} {
		write(path+".sigstore.json", "signature of "+path)
		for _, name := range []string{path, path + ".sigstore.json"} {
			if err := os.WriteFile(filepath.Join(published, filepath.Base(name)), readFixtureBytes(t, filepath.Join(dir, name)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	handoffCLI(t, cli, dir, "release", "files", "manifest")
	verify := func(buildZip []byte, files map[string][]byte) error {
		t.Helper()

		return verifyGoHandoffs(t, cli, run, published, buildZip, artifactZip(t, files, "_release-sign/"))
	}
	signed := snapshot()
	if err := verify(build, signed); err != nil {
		t.Fatal(err)
	}
	wantRejection := func(err error, diagnostic string) {
		t.Helper()
		if !errors.Is(err, live.ErrVerification) || !strings.Contains(err.Error(), diagnostic) {
			t.Fatalf("expected verification failure containing %q, got %v", diagnostic, err)
		}
	}
	other := run
	other.Release.Body = "unrelated notes"
	wantRejection(verifyGoHandoffs(t, cli, other, published, build, artifactZip(t, signed, "_release-sign/")),
		"published release body differs from signer notes")
	unsigned["dist/release-files.json"] = signed["dist/release-files.json"]
	wantRejection(verify(artifactZip(t, unsigned, "_release-build/"), signed), "build: unexpected handoff bytes for dist/release-files.json")
	signed["digest"] = []byte(strings.Repeat("0", 64) + "\n")
	wantRejection(verify(build, signed), "signer: incorrect dist digest")
	// Even a self-consistent signer archive must match the published bytes.
	write("dist/slsa-provenance.intoto.json", `{"other":true}`)
	wantRejection(verify(build, snapshot()), "signer: unexpected handoff bytes for dist/slsa-provenance.intoto.json")
}
