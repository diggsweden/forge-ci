// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The native job runs Cargo. The signer receives only its digest-bound patch
// and a fresh checkout, never the native job's working tree.
func TestVersionBumpPlan_CargoPatchHandoff(t *testing.T) {
	t.Parallel()
	lockToolchains(t, "cargo")

	requireTool(t, "cargo")
	requireTool(t, "git")
	const declaration = "artifacts:\n  - name: cargo-hello\n    project-type: cargo\n"
	checkout := func() string {
		t.Helper()
		dir := copyTree(t, fixture("cargo-hello"))
		writeHandoffFile(t, filepath.Join(dir, ".forge-ci", "artifacts.yml"), declaration)
		writeHandoffFile(t, filepath.Join(dir, "CHANGELOG.md"), "# Changelog\n")
		gitAt(t, dir, "init", "-q")
		gitAt(t, dir, "add", ".")
		gitAt(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "seed")

		return dir
	}
	builder, signer := checkout(), checkout()
	work := t.TempDir()
	plan, matrix := filepath.Join(work, "prepare.json"), filepath.Join(work, "versions.json")
	patch, paths := filepath.Join(work, "version-bump.patch"), filepath.Join(work, "paths")
	if _, stderr, code := run(t, runOpts{dir: builder}, "plan", "release-versions",
		"--runtime-image-rust", "registry.invalid/rust@sha256:"+strings.Repeat("a", 64),
		"--matrix-output", matrix, "--prepare-plan-output", plan); code != 0 {
		t.Fatalf("plan versions: %s", stderr)
	}
	var jobs []map[string]string
	decodeJSON(t, "version jobs", readFile(t, matrix), &jobs)
	if len(jobs) != 1 || jobs[0]["family"] != "rust" || jobs[0]["project-type"] != "cargo" {
		t.Fatalf("want only the Rust version job, got %v", jobs)
	}
	args := []string{"version", "bump-plan", "--version", "1.2.3", "--prepare-stage-plan-json", readFile(t, plan)}
	output := filepath.Join(work, "outputs")
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_OUTPUT": output}
	if _, stderr, code := run(t, runOpts{dir: builder, env: env}, append(args, "--project-type", "cargo", "--cargo-lock-offline", "--patch-output", patch)...); code != 0 {
		t.Fatalf("produce patch: %s", stderr)
	}
	digest := parseGHAOutputs(t, output)["patch-digest"]
	if digest != sha256File(t, patch) {
		t.Fatal("native job did not emit the SHA-256 of its patch")
	}
	apply := func(digest string) (string, int) {
		t.Helper()
		_, stderr, code := run(t, runOpts{dir: signer}, append(args, "--patch", patch, "--patch-sha256", digest, "--paths-file", paths)...)
		if code != 0 && fileExists(paths) {
			t.Fatal("refused patch left a commit paths file")
		}

		return stderr, code
	}
	if stderr, code := apply(strings.Repeat("0", 64)); code != exitValidation || !strings.Contains(stderr, "differs from its key-free job's digest") {
		t.Fatalf("wrong digest: exit %d: %s", code, stderr)
	}
	// A compromised producer can also supply a matching digest. It must
	// still be unable to patch sources outside the planned version files.
	originalPatch := readFile(t, patch)
	writeHandoffFile(t, patch, strings.ReplaceAll(originalPatch, "Cargo.toml", "src/main.rs"))
	if stderr, code := apply(sha256File(t, patch)); code != exitValidation || !strings.Contains(stderr, "src/main.rs is not a project file the bump may change") {
		t.Fatalf("unplanned file: exit %d: %s", code, stderr)
	}
	writeHandoffFile(t, patch, originalPatch)
	if changed := gitAt(t, signer, "status", "--porcelain"); changed != "" {
		t.Fatalf("rejected patch changed checkout: %s", changed)
	}
	if stderr, code := apply(digest); code != 0 {
		t.Fatalf("apply patch: %s", stderr)
	}
	if got := strings.TrimSpace(readFile(t, paths)); got != "Cargo.lock\nCargo.toml" {
		t.Fatalf("unexpected commit paths: %q", got)
	}
	for _, file := range []string{"Cargo.toml", "Cargo.lock"} {
		original := gitAt(t, signer, "show", "HEAD:"+file)
		want := strings.Replace(original, `"0.3.1"`, `"1.2.3"`, 1)
		if want == original || strings.TrimSpace(readFile(t, filepath.Join(signer, file))) != strings.TrimSpace(want) {
			t.Errorf("%s: expected only the package version to change", file)
		}
	}

	// Build only what the signer's paths file handed to Git. The fixture
	// prints CARGO_PKG_VERSION, independent of the release label on the build.
	gitAt(t, signer, "add", "--pathspec-from-file="+paths)
	gitAt(t, signer, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "release")
	release := filepath.Join(work, "release")
	gitAt(t, signer, "worktree", "add", "--detach", release, "HEAD")
	platform := runtime.GOOS + "/" + runtime.GOARCH
	if _, stderr, code := run(t, runOpts{dir: release, env: map[string]string{"CARGO_NET_OFFLINE": "true"}},
		"build", "cargo", "run", "--platforms", platform, "--version", "v1.2.3", "--build-sbom=false"); code != 0 {
		t.Fatalf("build release: exit %d: %s", code, stderr)
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	binary := filepath.Join(release, "dist", target, "cargo-hello-"+target)
	if out, err := toolCommand(t, release, nil, binary).CombinedOutput(); err != nil || string(out) != "cargo-hello 1.2.3\n" {
		t.Fatalf("release binary: got %q, err %v; want cargo-hello 1.2.3", out, err)
	}
}
