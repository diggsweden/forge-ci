// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package bootstrap

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/testutil/evidence"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
)

func runSourcedScript(t *testing.T, script, body string, env map[string]string) (string, string, error) {
	t.Helper()
	root := t.TempDir()

	tools := filepath.Join(root, "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	// Only file utilities and explicitly supplied fixture binaries are visible;
	// no ambient installer, credentials, or shell initialization is inherited.
	for _, tool := range []string{"bash", "basename", "dirname", "uname", "mktemp", "mkdir", "rm", "cp", "mv", "chmod", "install", "tar", "gzip", "unzip", "sha256sum", "shasum", "awk", "cut", "tr", "grep", "head", "cat", "ldd"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			continue
		}

		if err := os.Symlink(path, filepath.Join(tools, tool)); err != nil {
			t.Fatal(err)
		}
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}

	mockbinary.WriteExecutable(t, filepath.Join(tools, "curl"), []byte("#!/usr/bin/env bash\nprintf 'unexpected download attempt\\n' >&2\nexit 97\n"))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bash, "-c", "source \"$1\"; "+body, "_", script)
	cmd.WaitDelay = time.Second
	vars := map[string]string{"HOME": root, "TMPDIR": root, "CI_TEMP_DIR": root, "LC_ALL": "C", "PATH": tools}

	for key, value := range env {
		if key == "PATH" {
			value += string(os.PathListSeparator) + tools
		}

		vars[key] = value
	}

	for key, value := range vars {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	var stdout, stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()

	return stdout.String(), stderr.String(), err
}

func TestVerifiedDownload_RejectsIntegrityFailure(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "upstream")
	if err := os.WriteFile(fixture, []byte("tampered archive\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(t.TempDir(), "download")
	body := `curl() { cp "$FIXTURE" "${*: -1}"; }; ci_download_verified https://example.invalid/tool.tar.gz "$DESTINATION" ` + strings.Repeat("0", 64)

	_, stderr, err := runSourcedScript(t, "install-common.sh", body, map[string]string{
		"FIXTURE":     fixture,
		"DESTINATION": destination,
	})
	if err == nil {
		t.Fatal("download with a mismatching pinned checksum succeeded")
	}

	if !strings.Contains(stderr, "SHA-256 mismatch") {
		t.Fatalf("stderr = %q, want SHA-256 mismatch", stderr)
	}

	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatalf("rejected download was not removed: %v", statErr)
	}
}

func TestVerifiedDownload_RejectsMissingPinBeforeNetwork(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "download")
	marker := filepath.Join(t.TempDir(), "curl-called")
	body := `curl() { printf called >"$CURL_MARKER"; }; ci_download_verified https://example.invalid/tool "$DESTINATION" ""`

	_, stderr, err := runSourcedScript(t, "install-common.sh", body, map[string]string{
		"CURL_MARKER": marker,
		"DESTINATION": destination,
	})
	if err == nil || !strings.Contains(stderr, "pinned SHA-256 is required") {
		t.Fatalf("missing pin result: err=%v stderr=%q", err, stderr)
	}

	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("curl ran before pin validation: %v", statErr)
	}
}

func TestPlatformNormalization_CoversInstallerAliases(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		function string
		input    string
		want     string
	}{
		{"ci_normalize_os", "Linux", "linux"},
		{"ci_normalize_os", "linux", "linux"},
		{"ci_normalize_os", "Darwin", "darwin"},
		{"ci_normalize_os", "darwin", "darwin"},
		{"ci_normalize_arch", "x86_64", "amd64"},
		{"ci_normalize_arch", "amd64", "amd64"},
		{"ci_normalize_arch", "aarch64", "arm64"},
		{"ci_normalize_arch", "arm64", "arm64"},
		{"ci_normalize_arch", "armv7l", "arm"},
	} {
		t.Run(tc.function+"/"+tc.input, func(t *testing.T) {
			t.Parallel()

			stdout, stderr, err := runSourcedScript(t, "install-common.sh", tc.function+` "$INPUT"`, map[string]string{"INPUT": tc.input})
			if err != nil || stderr != "" || stdout != tc.want {
				t.Fatalf("stdout=%q stderr=%q err=%v; want %q, empty stderr, nil", stdout, stderr, err, tc.want)
			}
		})
	}

	for _, input := range []string{"FreeBSD", "riscv64"} {
		t.Run("unsupported/"+input, func(t *testing.T) {
			t.Parallel()

			function := "ci_normalize_os"
			if input == "riscv64" {
				function = "ci_normalize_arch"
			}

			stdout, stderr, err := runSourcedScript(t, "install-common.sh", function+` "$INPUT"`, map[string]string{"INPUT": input})
			if err == nil || stdout != "" || stderr != "" {
				t.Fatalf("stdout=%q stderr=%q err=%v; want a silent refusal", stdout, stderr, err)
			}
		})
	}
}

// pinnedInstallerCase is one installer on one platform branch. An empty os
// and arch mean Linux x86_64.
type pinnedInstallerCase struct{ tool, url, entry, os, arch string }

func TestPinnedInstallers_VerifyExactDownloadBeforeInstalling(t *testing.T) {
	t.Parallel()

	for _, tc := range []pinnedInstallerCase{
		{"trivy", "https://github.com/aquasecurity/trivy/releases/download/v{version}/trivy_{version}_Linux-64bit.tar.gz", "trivy", "", ""},
		{"syft", "https://github.com/anchore/syft/releases/download/v{version}/syft_{version}_linux_amd64.tar.gz", "syft", "", ""},
		{"cargo-cyclonedx", "https://github.com/CycloneDX/cyclonedx-rust-cargo/releases/download/cargo-cyclonedx-{version}/cargo-cyclonedx-x86_64-unknown-linux-gnu.tar.xz", "cargo-cyclonedx-x86_64-unknown-linux-gnu/cargo-cyclonedx", "", ""},
		{"cargo-cyclonedx", "https://github.com/CycloneDX/cyclonedx-rust-cargo/releases/download/cargo-cyclonedx-{version}/cargo-cyclonedx-aarch64-unknown-linux-gnu.tar.xz", "cargo-cyclonedx-aarch64-unknown-linux-gnu/cargo-cyclonedx", "Linux", "aarch64"},
		{"cargo-cyclonedx", "https://github.com/CycloneDX/cyclonedx-rust-cargo/releases/download/cargo-cyclonedx-{version}/cargo-cyclonedx-x86_64-apple-darwin.tar.xz", "cargo-cyclonedx-x86_64-apple-darwin/cargo-cyclonedx", "Darwin", "x86_64"},
		{"cargo-cyclonedx", "https://github.com/CycloneDX/cyclonedx-rust-cargo/releases/download/cargo-cyclonedx-{version}/cargo-cyclonedx-aarch64-apple-darwin.tar.xz", "cargo-cyclonedx-aarch64-apple-darwin/cargo-cyclonedx", "Darwin", "arm64"},
		{"cyclonedx-gomod", "https://github.com/CycloneDX/cyclonedx-gomod/releases/download/v{version}/cyclonedx-gomod_{version}_linux_amd64.tar.gz", "cyclonedx-gomod", "", ""},
		{"cyclonedx-gomod", "https://github.com/CycloneDX/cyclonedx-gomod/releases/download/v{version}/cyclonedx-gomod_{version}_linux_arm64.tar.gz", "cyclonedx-gomod", "Linux", "aarch64"},
		{"cyclonedx-gomod", "https://github.com/CycloneDX/cyclonedx-gomod/releases/download/v{version}/cyclonedx-gomod_{version}_darwin_amd64.tar.gz", "cyclonedx-gomod", "Darwin", "x86_64"},
		{"cyclonedx-gomod", "https://github.com/CycloneDX/cyclonedx-gomod/releases/download/v{version}/cyclonedx-gomod_{version}_darwin_arm64.tar.gz", "cyclonedx-gomod", "Darwin", "arm64"},
		{"cosign", "https://github.com/sigstore/cosign/releases/download/v{version}/cosign-linux-amd64", "", "", ""},
		{"gh", "https://github.com/cli/cli/releases/download/v{version}/gh_{version}_linux_amd64.tar.gz", "gh_{version}_linux_amd64/bin/gh", "", ""},
		{"glab", "https://gitlab.com/gitlab-org/cli/-/releases/v{version}/downloads/glab_{version}_linux_amd64.tar.gz", "bin/glab", "", ""},
		{"git-cliff", "https://github.com/orhun/git-cliff/releases/download/v{version}/git-cliff-{version}-x86_64-unknown-linux-gnu.tar.gz", "git-cliff-{version}/git-cliff", "", ""},
		{"yq", "https://github.com/mikefarah/yq/releases/download/v{version}/yq_linux_amd64", "", "", ""},
		{"jq", "https://github.com/jqlang/jq/releases/download/jq-{version}/jq-linux-amd64", "", "", ""},
		{"mise", "https://github.com/jdx/mise/releases/download/v{version}/mise-v{version}-linux-x64", "", "", ""},
		{"publiccode-parser", "https://github.com/italia/publiccode-parser-go/releases/download/v{version}/publiccode-parser-go_Linux_x86_64.tar.gz", "publiccode-parser", "", ""},
		{"forgejo-runner", "https://code.forgejo.org/forgejo/runner/releases/download/v{version}/forgejo-runner-{version}-linux-amd64", "", "", ""},
		{"forgejo-runner", "https://code.forgejo.org/forgejo/runner/releases/download/v{version}/forgejo-runner-{version}-linux-arm64", "", "Linux", "aarch64"},
		{"trivy", "https://github.com/aquasecurity/trivy/releases/download/v{version}/trivy_{version}_Linux-ARM64.tar.gz", "trivy", "Linux", "aarch64"},
		{"trivy", "https://github.com/aquasecurity/trivy/releases/download/v{version}/trivy_{version}_macOS-ARM64.tar.gz", "trivy", "Darwin", "arm64"},
		{"syft", "https://github.com/anchore/syft/releases/download/v{version}/syft_{version}_linux_arm64.tar.gz", "syft", "Linux", "aarch64"},
		{"syft", "https://github.com/anchore/syft/releases/download/v{version}/syft_{version}_darwin_amd64.tar.gz", "syft", "Darwin", "x86_64"},
		{"syft", "https://github.com/anchore/syft/releases/download/v{version}/syft_{version}_darwin_arm64.tar.gz", "syft", "Darwin", "arm64"},
		{"cosign", "https://github.com/sigstore/cosign/releases/download/v{version}/cosign-linux-arm64", "", "Linux", "aarch64"},
		{"cosign", "https://github.com/sigstore/cosign/releases/download/v{version}/cosign-darwin-arm64", "", "Darwin", "arm64"},
		{"gh", "https://github.com/cli/cli/releases/download/v{version}/gh_{version}_linux_arm64.tar.gz", "gh_{version}_linux_arm64/bin/gh", "Linux", "arm64"},
		{"glab", "https://gitlab.com/gitlab-org/cli/-/releases/v{version}/downloads/glab_{version}_linux_arm64.tar.gz", "bin/glab", "Linux", "aarch64"},
		{"glab", "https://gitlab.com/gitlab-org/cli/-/releases/v{version}/downloads/glab_{version}_darwin_arm64.tar.gz", "bin/glab", "Darwin", "arm64"},
		{"git-cliff", "https://github.com/orhun/git-cliff/releases/download/v{version}/git-cliff-{version}-aarch64-unknown-linux-gnu.tar.gz", "git-cliff-{version}/git-cliff", "Linux", "aarch64"},
		{"git-cliff", "https://github.com/orhun/git-cliff/releases/download/v{version}/git-cliff-{version}-x86_64-apple-darwin.tar.gz", "git-cliff-{version}/git-cliff", "Darwin", "amd64"},
		{"yq", "https://github.com/mikefarah/yq/releases/download/v{version}/yq_linux_arm", "", "Linux", "armv7l"},
		{"yq", "https://github.com/mikefarah/yq/releases/download/v{version}/yq_darwin_arm64", "", "Darwin", "arm64"},
		{"jq", "https://github.com/jqlang/jq/releases/download/jq-{version}/jq-linux-arm64", "", "Linux", "aarch64"},
		{"jq", "https://github.com/jqlang/jq/releases/download/jq-{version}/jq-macos-arm64", "", "Darwin", "arm64"},
		{"mise", "https://github.com/jdx/mise/releases/download/v{version}/mise-v{version}-linux-arm64", "", "Linux", "aarch64"},
		{"mise", "https://github.com/jdx/mise/releases/download/v{version}/mise-v{version}-macos-x64", "", "Darwin", "x86_64"},
		{"publiccode-parser", "https://github.com/italia/publiccode-parser-go/releases/download/v{version}/publiccode-parser-go_Linux_arm64.tar.gz", "publiccode-parser", "Linux", "aarch64"},
		{"publiccode-parser", "https://github.com/italia/publiccode-parser-go/releases/download/v{version}/publiccode-parser-go_Darwin_arm64.tar.gz", "publiccode-parser", "Darwin", "arm64"},
	} {
		if tc.os == "" {
			tc.os, tc.arch = "Linux", "x86_64"
		}

		t.Run(strings.Join([]string{tc.tool, tc.os, tc.arch}, "/"), func(t *testing.T) {
			t.Parallel()

			for _, mode := range []installerMode{installMatching, installTampered, installDownloadFails} {
				t.Run(string(mode), func(t *testing.T) {
					checkPinnedInstaller(t, tc, mode)
				})
			}
		})
	}
}

type installerMode string

const (
	installMatching      installerMode = "matching checksum"
	installTampered      installerMode = "different checksum"
	installDownloadFails installerMode = "download fails midway"
)

// requireInstallerFailureCleansUp requires a refused install to report its
// reason and to leave nothing in the tool's directory: no installed binary,
// partial download, archive or extraction.
func requireInstallerFailureCleansUp(t *testing.T, mode installerMode, runErr error, stderr, installDir string) {
	t.Helper()

	// Trivy and Syft report a failed download as a failed install.
	want := "SHA-256 mismatch"
	if mode == installDownloadFails {
		want = "ERROR: Failed to "
	}

	if runErr == nil || !strings.Contains(stderr, want) {
		t.Errorf("%s: err=%v stderr=%q, want %q", mode, runErr, stderr, want)
	}

	if entries, readErr := os.ReadDir(installDir); readErr != nil && !errors.Is(readErr, os.ErrNotExist) || len(entries) != 0 {
		t.Errorf("%s left %v in %s (read error %v)", mode, entries, installDir, readErr)
	}
}

func checkPinnedInstaller(t *testing.T, tc pinnedInstallerCase, mode installerMode) {
	t.Helper()
	checkPinnedInstallerWith(t, tc, mode, nil)
}

func checkPinnedInstallerWith(t *testing.T, tc pinnedInstallerCase, mode installerMode, extra map[string]string) {
	t.Helper()
	root, scriptDir, binDir := t.TempDir(), t.TempDir(), t.TempDir()
	fixture := filepath.Join(root, "download")
	version := pinnedVersion(t, tc.tool)
	tc.url = strings.ReplaceAll(tc.url, "{version}", version)
	tc.entry = strings.ReplaceAll(tc.entry, "{version}", version)
	reviewed := pinnedSHA256(t, tc.tool, tc.os, tc.arch)
	binary := []byte("#!/usr/bin/env bash\nprintf 'GitVersion: v" + version + "\\n{\"version\":\"fixture\"}\\n'\n")
	writeFixture := func(body []byte) {
		if tc.entry != "" {
			writeInstallerTarball(t, fixture, tc.entry, body)
		} else if err := os.WriteFile(fixture, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(binary)

	pin := sha256sumFile(t, fixture)
	script := "install-" + tc.tool + ".sh"

	body, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Count(string(body), reviewed) != 1 {
		t.Fatal("reviewed platform pin missing or ambiguous")
	}
	// Substitute only the reviewed literal pin in this owned copy. The real
	// download/checksum code must still validate the fixture bytes.
	body = []byte(strings.Replace(string(body), reviewed, pin, 1))
	if writeErr := os.WriteFile(filepath.Join(scriptDir, script), body, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}

	common, err := os.ReadFile("install-common.sh")
	if err != nil {
		t.Fatal(err)
	}

	if writeErr := os.WriteFile(filepath.Join(scriptDir, "install-common.sh"), common, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}

	if mode == installTampered {
		writeFixture(append(bytes.Clone(binary), []byte("# changed\n")...))
	}

	writeFakeCurl(t, binDir)

	ambientMarker := filepath.Join(root, "ambient-called")

	if tc.tool == "cosign" || tc.tool == "syft" {
		ambient := "#!/usr/bin/env bash\nprintf called > \"$AMBIENT_MARKER\"\nprintf 'GitVersion: v" + version + "\\n'\n"
		mockbinary.WriteExecutable(t, filepath.Join(binDir, tc.tool), []byte(ambient))
	}

	command := `uname() { case "$1" in -s) printf ` + tc.os + ` ;; -m) printf ` + tc.arch + ` ;; esac; }; install_` + strings.ReplaceAll(tc.tool, "-", "_")
	// cargo-cyclonedx is unpacked by the verified engine, through the
	// run_forge_ci of the caller's lib-forge-ci.sh: no forge-ci is on PATH
	// here. The engine's own tests cover the .tar.xz extraction, this
	// stand-in the script's call to it.
	if tc.tool == "cargo-cyclonedx" {
		command = `run_forge_ci() { test "$1 $2 $3 $5" = 'platform extract-archive --archive --output-dir' && mkdir -p "$6" && tar -xzf "$4" -C "$6" --strip-components=1; }; ` + command
	}

	failDownload := ""
	if mode == installDownloadFails {
		failDownload = "1"
	}

	env := map[string]string{
		"PATH": binDir, "CI_TEMP_DIR": root, "OS": tc.os, "ARCH": tc.arch,
		"INSTALLER_FIXTURE": fixture, "EXPECTED_DOWNLOAD_URL": tc.url, "AMBIENT_MARKER": ambientMarker,
		"FAKE_CURL_FAIL_AFTER_PARTIAL": failDownload,
	}
	maps.Copy(env, extra)

	_, stderr, runErr := runSourcedScript(t, filepath.Join(scriptDir, script), command, env)
	if _, statErr := os.Stat(ambientMarker); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("ambient %s executed: %v", tc.tool, statErr)
	}

	installDir := filepath.Join(root, tc.tool+"-bin")
	installed := filepath.Join(installDir, tc.tool)

	if mode != installMatching {
		requireInstallerFailureCleansUp(t, mode, runErr, stderr, installDir)

		return
	}

	if runErr != nil {
		t.Fatalf("installation failed: %v stderr=%s", runErr, stderr)
	}

	got, err := os.ReadFile(installed)
	if err != nil || !bytes.Equal(got, binary) {
		t.Errorf("installed bytes differ: %v", err)
	}

	if tc.tool == "git-cliff" {
		archives, globErr := filepath.Glob(filepath.Join(filepath.Dir(installed), "*.tar.gz"))
		if globErr != nil || len(archives) != 0 {
			t.Errorf("git-cliff archive cleanup failed: %v %v", archives, globErr)
		}
	}
}

// pinnedTools are the installers whose pins are a <TOOL>_PINS table that
// ci_install_pinned reads. install-forgejo-runner.sh still resolves its own.
var pinnedTools = []string{"cargo-cyclonedx", "cosign", "cyclonedx-gomod", "gh", "git-cliff", "glab", "jq", "mise", "publiccode-parser", "syft", "trivy", "yq"}

// shellName is tool's prefix of its script's variables: GIT_CLIFF for git-cliff.
func shellName(tool string) string { return strings.ToUpper(strings.ReplaceAll(tool, "-", "_")) }

// pinnedVersion is tool's pinned version without a leading v, as its script
// holds it. The cases below write {version} for it, so a bump changes only
// the script.
func pinnedVersion(t *testing.T, tool string) string {
	t.Helper()

	stdout, stderr, err := runSourcedScript(t, "install-"+tool+".sh", `printf '%s' "${`+shellName(tool)+`_VERSION#v}"`, nil)
	if err != nil || stdout == "" {
		t.Fatalf("%s version: %q %v %q", tool, stdout, err, stderr)
	}

	return stdout
}

// pinnedAssetBody prints "<asset> <sha256> <binary>" for the OS and ARCH the
// script runs with.
func pinnedAssetBody(tool string) string {
	if tool == "forgejo-runner" {
		return `dist="$(resolve_forgejo_runner_asset)" && sha="$(resolve_forgejo_runner_sha256 "$dist")" && printf '%s %s -' "$dist" "$sha"`
	}

	name := shellName(tool)

	return `ci_pinned_asset ` + tool + ` "$` + name + `_VERSION" "$` + name + `_PINS"`
}

// pinnedSHA256 is the SHA-256 tool's script pins for the asset of os/arch.
func pinnedSHA256(t *testing.T, tool, os, arch string) string {
	t.Helper()

	stdout, stderr, err := runSourcedScript(t, "install-"+tool+".sh", pinnedAssetBody(tool), map[string]string{"OS": os, "ARCH": arch})

	fields := strings.Fields(stdout)
	if err != nil || len(fields) != 3 || !container.ValidSHA256Hex(fields[1]) {
		t.Fatalf("%s %s/%s pin: %q %v %q", tool, os, arch, stdout, err, stderr)
	}

	return fields[1]
}

// Every installer but the package-manager one and forgejo-runner holds its
// pins in one table: a row per platform, a well-formed SHA-256, a bare binary
// exactly when the asset is no archive, and the version written once, in
// <TOOL>_VERSION, so that a bump edits it and the checksums and nothing else.
func TestPinsTables_AreWellFormed(t *testing.T) {
	t.Parallel()

	scripts, err := filepath.Glob("install-*.sh")
	if err != nil {
		t.Fatal(err)
	}

	for _, script := range scripts {
		tool := strings.TrimSuffix(strings.TrimPrefix(script, "install-"), ".sh")
		if tool != "common" && tool != "buildah" && tool != "forgejo-runner" && !slices.Contains(pinnedTools, tool) {
			t.Errorf("%s holds no pins table that pinnedTools names", script)
		}
	}

	table := regexp.MustCompile(`(?s)\nreadonly ([A-Z_]+)_PINS='\n(.*?)'\n`)
	platforms := []string{"linux/amd64", "linux/arm64", "linux/arm", "darwin/amd64", "darwin/arm64"}

	for _, tool := range pinnedTools {
		body, err := os.ReadFile("install-" + tool + ".sh")
		if err != nil {
			t.Fatal(err)
		}

		match := table.FindSubmatch(body)
		if match == nil || string(match[1]) != shellName(tool) {
			t.Errorf("install-%s.sh has no %s_PINS table", tool, shellName(tool))

			continue
		}

		if version := pinnedVersion(t, tool); strings.Count(string(body), version) != 1 {
			t.Errorf("install-%s.sh names version %s outside %s_VERSION; write {version}", tool, version, shellName(tool))
		}

		var seen []string

		for row := range strings.SplitSeq(strings.TrimSpace(string(match[2])), "\n") {
			fields := strings.Fields(row)
			if len(fields) != 4 || !slices.Contains(platforms, fields[0]) || slices.Contains(seen, fields[0]) || !container.ValidSHA256Hex(fields[2]) {
				t.Errorf("install-%s.sh: row %q is not <new os/arch> <asset> <sha256> <binary>", tool, row)

				continue
			}

			seen = append(seen, fields[0])

			archive := strings.HasSuffix(fields[1], ".tar.gz") || strings.HasSuffix(fields[1], ".zip") || strings.HasSuffix(fields[1], ".tar.xz")
			if archive == (fields[3] == "-") {
				t.Errorf("install-%s.sh: row %q names a binary in an archive and only there", tool, row)
			}
		}
	}
}

// A row without a pinned SHA-256 stops the install before any download.
func TestInstallPinned_RefusesAnUnpinnedRowBeforeNetwork(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "curl-called")
	body := `curl() { printf called >"$CURL_MARKER"; }
ci_install_pinned tool v1.0.0 'https://example.invalid/{asset}' 'linux/amd64 tool-{version} 0123 -'`

	_, stderr, err := runSourcedScript(t, "install-common.sh", body, map[string]string{
		"OS": "Linux", "ARCH": "x86_64", "CI_TEMP_DIR": t.TempDir(), "CURL_MARKER": marker,
	})
	if err == nil || !strings.Contains(stderr, "no pinned SHA-256 and binary for tool asset tool-1.0.0") {
		t.Fatalf("unhashed asset result: err=%v stderr=%q", err, stderr)
	}

	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("network ran before hash resolution: %v", statErr)
	}
}

func TestInstallGH_DarwinUsesZipExtraction(t *testing.T) {
	evidence.RequireTool(t, "unzip")

	fixture := filepath.Join(t.TempDir(), "gh.zip")
	writeGHZip(t, fixture, "gh_"+pinnedVersion(t, "gh")+"_macOS_arm64")
	installDir := t.TempDir()
	body := `command() {
  if [[ "$1" == -v && "$2" == gh && ! -x "$INSTALL_DIR/gh" ]]; then return 1; fi
  builtin command "$@"
}
ci_install_dir() { printf '%s' "$INSTALL_DIR"; }
ci_download_verified() { cp "$FIXTURE" "$2"; }
install_gh`

	stdout, stderr, err := runSourcedScript(t, "install-gh.sh", body, map[string]string{
		"OS": "Darwin", "ARCH": "arm64", "INSTALL_DIR": installDir, "FIXTURE": fixture,
	})
	if err != nil {
		t.Fatalf("Darwin gh install: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
	}

	if _, err := os.Stat(filepath.Join(installDir, "gh")); err != nil {
		t.Fatalf("Darwin ZIP binary was not flattened: %v", err)
	}
}

func writeGHZip(t *testing.T, path, root string) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	zw := zip.NewWriter(file)

	entry, err := zw.Create(root + "/bin/gh")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := entry.Write([]byte("#!/usr/bin/env bash\nprintf 'gh test-version\\n'\n")); err != nil {
		t.Fatal(err)
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeInstallerTarball(t *testing.T, path, entryName string, body []byte) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = file.Close() }()

	gz := gzip.NewWriter(file)

	defer func() { _ = gz.Close() }()

	tw := tar.NewWriter(gz)

	defer func() { _ = tw.Close() }()

	hdr := &tar.Header{Name: entryName, Mode: 0o755, Size: int64(len(body))}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}

	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
}

func sha256sumFile(t *testing.T, path string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(body)

	return hex.EncodeToString(sum[:])
}

func writeFakeCurl(t *testing.T, dir string) {
	t.Helper()
	// Recognize only the configured fixture URL; never delegate to a real client.
	body := `#!/usr/bin/env bash
set -euo pipefail
dest=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) dest="$2"; shift 2 ;;
    file://*) url="$1"; shift ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
if [ -z "$dest" ] || [ -z "$url" ]; then
  echo "fake curl: missing -o or url" >&2
  exit 2
fi
if [[ -n "${INSTALLER_FIXTURE:-}" ]]; then
  [[ "$url" == "$EXPECTED_DOWNLOAD_URL" ]] || { printf 'unexpected download URL\n' >&2; exit 2; }
  src="$INSTALLER_FIXTURE"
elif [[ -n "${RELEASE_FIXTURE_ROOT:-}" ]]; then
  base=https://github.com/diggsweden/forge-ci/releases/download/
  [[ "$url" == "$base"* ]] || { printf 'unexpected release URL\n' >&2; exit 2; }
  src="$RELEASE_FIXTURE_ROOT/${url#"$base"}"
else
  [[ "$url" == file://* ]] || { printf 'only owned file fixtures are supported\n' >&2; exit 2; }
  src="${url#file://}"
fi
if [[ -n "${FAKE_CURL_FAIL_AFTER_PARTIAL:-}" ]]; then
  head -c 3 "$src" >"$dest"
  exit 18
fi
cp "$src" "$dest"
`
	mockbinary.WriteExecutable(t, filepath.Join(dir, "curl"), []byte(body))
}

// TestInstallerResolvers_EveryPlatformAndAliasHasAPinnedAsset resolves every
// supported OS and architecture spelling for each installer to its exact
// release asset and requires that asset to have a pinned SHA-256. An
// unsupported architecture on a supported OS, and an unsupported OS, are
// refused before any pin lookup.
func TestInstallerResolvers_EveryPlatformAndAliasHasAPinnedAsset(t *testing.T) {
	t.Parallel()

	type platform struct{ os, arch string }

	linuxAMD64 := []platform{{"Linux", "x86_64"}, {"Linux", "amd64"}}
	linuxARM64 := []platform{{"Linux", "aarch64"}, {"Linux", "arm64"}}
	darwinAMD64 := []platform{{"Darwin", "x86_64"}, {"Darwin", "amd64"}}
	darwinARM64 := []platform{{"Darwin", "arm64"}, {"Darwin", "aarch64"}}

	for _, tool := range []struct {
		name        string
		assets      map[string][]platform
		unsupported []platform
	}{
		{name: "gh", assets: map[string][]platform{
			"gh_{version}_linux_amd64.tar.gz": linuxAMD64, "gh_{version}_linux_arm64.tar.gz": linuxARM64,
			"gh_{version}_macOS_amd64.zip": darwinAMD64, "gh_{version}_macOS_arm64.zip": darwinARM64,
		}},
		{name: "glab", assets: map[string][]platform{
			"glab_{version}_linux_amd64.tar.gz": linuxAMD64, "glab_{version}_linux_arm64.tar.gz": linuxARM64,
			"glab_{version}_darwin_amd64.tar.gz": darwinAMD64, "glab_{version}_darwin_arm64.tar.gz": darwinARM64,
		}},
		{name: "git-cliff", assets: map[string][]platform{
			"git-cliff-{version}-x86_64-unknown-linux-gnu.tar.gz": linuxAMD64, "git-cliff-{version}-aarch64-unknown-linux-gnu.tar.gz": linuxARM64,
			"git-cliff-{version}-x86_64-apple-darwin.tar.gz": darwinAMD64, "git-cliff-{version}-aarch64-apple-darwin.tar.gz": darwinARM64,
		}},
		{name: "yq", assets: map[string][]platform{
			"yq_linux_amd64": linuxAMD64, "yq_linux_arm64": linuxARM64,
			"yq_linux_arm":    {{"Linux", "armv6l"}, {"Linux", "armv7l"}, {"Linux", "arm"}},
			"yq_darwin_amd64": darwinAMD64, "yq_darwin_arm64": darwinARM64,
		}, unsupported: []platform{{"Darwin", "armv7l"}}},
		{name: "jq", assets: map[string][]platform{
			"jq-linux-amd64": linuxAMD64, "jq-linux-arm64": linuxARM64,
			"jq-macos-amd64": darwinAMD64, "jq-macos-arm64": darwinARM64,
		}},
		{name: "mise", assets: map[string][]platform{
			"mise-v{version}-linux-x64": linuxAMD64, "mise-v{version}-linux-arm64": linuxARM64,
			"mise-v{version}-macos-x64": darwinAMD64, "mise-v{version}-macos-arm64": darwinARM64,
		}},
		{name: "publiccode-parser", assets: map[string][]platform{
			"publiccode-parser-go_Linux_x86_64.tar.gz": linuxAMD64, "publiccode-parser-go_Linux_arm64.tar.gz": linuxARM64,
			"publiccode-parser-go_Darwin_x86_64.tar.gz": darwinAMD64, "publiccode-parser-go_Darwin_arm64.tar.gz": darwinARM64,
		}},
		{name: "cosign", assets: map[string][]platform{
			"cosign-linux-amd64": linuxAMD64, "cosign-linux-arm64": linuxARM64,
			"cosign-darwin-amd64": darwinAMD64, "cosign-darwin-arm64": darwinARM64,
		}},
		{name: "trivy", assets: map[string][]platform{
			"trivy_{version}_Linux-64bit.tar.gz": linuxAMD64, "trivy_{version}_Linux-ARM64.tar.gz": linuxARM64,
			"trivy_{version}_macOS-64bit.tar.gz": darwinAMD64, "trivy_{version}_macOS-ARM64.tar.gz": darwinARM64,
		}},
		{name: "syft", assets: map[string][]platform{
			"syft_{version}_linux_amd64.tar.gz": linuxAMD64, "syft_{version}_linux_arm64.tar.gz": linuxARM64,
			"syft_{version}_darwin_amd64.tar.gz": darwinAMD64, "syft_{version}_darwin_arm64.tar.gz": darwinARM64,
		}},
		{name: "cyclonedx-gomod", assets: map[string][]platform{
			"cyclonedx-gomod_{version}_linux_amd64.tar.gz": linuxAMD64, "cyclonedx-gomod_{version}_linux_arm64.tar.gz": linuxARM64,
			"cyclonedx-gomod_{version}_darwin_amd64.tar.gz": darwinAMD64, "cyclonedx-gomod_{version}_darwin_arm64.tar.gz": darwinARM64,
		}},
		{name: "cargo-cyclonedx", assets: map[string][]platform{
			"cargo-cyclonedx-x86_64-unknown-linux-gnu.tar.xz": linuxAMD64, "cargo-cyclonedx-aarch64-unknown-linux-gnu.tar.xz": linuxARM64,
			"cargo-cyclonedx-x86_64-apple-darwin.tar.xz": darwinAMD64, "cargo-cyclonedx-aarch64-apple-darwin.tar.xz": darwinARM64,
		}},
		// Linux uses release binaries; Apple Silicon builds the pinned source.
		{name: "forgejo-runner", assets: map[string][]platform{
			"forgejo-runner-{version}-linux-amd64": linuxAMD64, "forgejo-runner-{version}-linux-arm64": linuxARM64,
			"forgejo-runner-{version}-darwin-arm64": darwinARM64,
		}, unsupported: darwinAMD64},
	} {
		t.Run(tool.name, func(t *testing.T) {
			t.Parallel()

			script, body := "install-"+tool.name+".sh", pinnedAssetBody(tool.name)
			version := pinnedVersion(t, tool.name)

			for asset, platforms := range tool.assets {
				asset = strings.ReplaceAll(asset, "{version}", version)

				for _, target := range platforms {
					stdout, stderr, err := runSourcedScript(t, script, body, map[string]string{"OS": target.os, "ARCH": target.arch})

					fields := strings.Fields(stdout)
					if err != nil || len(fields) != 3 || fields[0] != asset || !container.ValidSHA256Hex(fields[1]) {
						t.Errorf("%s/%s: resolved %q (err %v, stderr %q), want %s with a pinned SHA-256",
							target.os, target.arch, stdout, err, stderr, asset)
					}
				}
			}

			refusal := "ERROR: unsupported " + tool.name + " platform: "
			for _, target := range append(tool.unsupported, platform{"Linux", "riscv64"}, platform{"Darwin", "ppc64"}, platform{"FreeBSD", "x86_64"}) {
				stdout, stderr, err := runSourcedScript(t, script, body, map[string]string{"OS": target.os, "ARCH": target.arch})
				if err == nil || stdout != "" || stderr != refusal+target.os+"/"+target.arch+"\n" {
					t.Errorf("%s/%s: stdout %q, stderr %q, err %v, want an unsupported-platform refusal", target.os, target.arch, stdout, stderr, err)
				}
			}
		})
	}
}

// An installer runs in one step and its tool in a later one: the image build
// installs trivy before the image scan. An exported PATH ends with the step, so
// the shared helper also records the directory in $GITHUB_PATH, which GitHub and
// Forgejo prepend to every later step's PATH.
func TestCIPrependPath_CarriesTheDirectoryIntoLaterSteps(t *testing.T) {
	t.Parallel()

	pathFile := filepath.Join(t.TempDir(), "github-path")

	stdout, stderr, err := runSourcedScript(t, "install-common.sh",
		`ci_prepend_path /opt/tool-bin && printf '%s\n' "${PATH%%:*}"`,
		map[string]string{"GITHUB_PATH": pathFile})
	if err != nil {
		t.Fatalf("ci_prepend_path: %v\n%s", err, stderr)
	}

	if strings.TrimSpace(stdout) != "/opt/tool-bin" {
		t.Errorf("this step's PATH starts with %q, want /opt/tool-bin", stdout)
	}

	body, err := os.ReadFile(pathFile)
	if err != nil {
		t.Fatal(err)
	}

	if string(body) != "/opt/tool-bin\n" {
		t.Errorf("GITHUB_PATH = %q, want the directory on one line", body)
	}
}

// Forgejo names its file FORGEJO_PATH and also sets GITHUB_PATH; the helper
// writes Forgejo's own, as setup-forge-ci.sh does, and only that one.
func TestCIPrependPath_PrefersForgejoPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	forgejoPath, githubPath := filepath.Join(dir, "forgejo-path"), filepath.Join(dir, "github-path")

	_, stderr, err := runSourcedScript(t, "install-common.sh", `ci_prepend_path /opt/tool-bin`,
		map[string]string{"FORGEJO_PATH": forgejoPath, "GITHUB_PATH": githubPath})
	if err != nil {
		t.Fatalf("ci_prepend_path: %v\n%s", err, stderr)
	}

	if body, readErr := os.ReadFile(forgejoPath); readErr != nil || string(body) != "/opt/tool-bin\n" {
		t.Errorf("FORGEJO_PATH = %q (%v), want the directory", body, readErr)
	}

	if _, statErr := os.Stat(githubPath); !os.IsNotExist(statErr) {
		t.Errorf("GITHUB_PATH was written too: %v", statErr)
	}
}

// TestPinnedInstallers_ReuseOnlyThePinnedVersion puts the tool on PATH as a
// fixture reporting a version the way the real tool does. Only the pinned
// version is reused; any other, an unreadable one included, goes on to the
// pinned download, which the inert curl of runSourcedScript then refuses.
func TestPinnedInstallers_ReuseOnlyThePinnedVersion(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ tool, pinned, other string }{
		{"trivy", "Version: {version}", "Version: {version}.1"},
		{"cyclonedx-gomod", "Version:          v{version}", "Version:          v{version}-rc1"},
		{"cargo-cyclonedx", "cargo-cyclonedx {version}", "cargo-cyclonedx {version}0"},
		{"git-cliff", "git-cliff {version}", "git-cliff 1{version}"},
		{"gh", "gh version {version} (2026-10-01)", "gh version {version}0 (2026-10-01)"},
		{"glab", "glab {version} (abc1234)", "glab {version}.0 (abc1234)"},
		{"yq", "yq (https://example.invalid/yq/) version v{version}", "yq version v{version}1"},
		{"mise", "{version} linux-x64 (2026-11-24)", "{version}.1 linux-x64 (2026-11-01)"},
		{"publiccode-parser", "publiccode-parser v{version}", ""},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			t.Parallel()

			version := pinnedVersion(t, tc.tool)
			tc.pinned = strings.ReplaceAll(tc.pinned, "{version}", version)
			tc.other = strings.ReplaceAll(tc.other, "{version}", version)

			for _, reported := range []string{tc.pinned, tc.other} {
				bin := t.TempDir()
				fixture := "#!/bin/sh\nprintf '%s\\n' '" + reported + "'\n"

				mockbinary.WriteExecutable(t, filepath.Join(bin, tc.tool), []byte(fixture))

				stdout, stderr, err := runSourcedScript(t, "install-"+tc.tool+".sh", "install_"+strings.ReplaceAll(tc.tool, "-", "_"),
					map[string]string{"PATH": bin})

				if reported == tc.pinned {
					if err != nil || !strings.Contains(stdout, "already installed") {
						t.Errorf("%q: err=%v stdout=%q stderr=%q, want the pinned tool reused", reported, err, stdout, stderr)
					}

					continue
				}

				if err == nil || !strings.Contains(stdout, "is not the pinned") || !strings.Contains(stderr, "unexpected download attempt") {
					t.Errorf("%q: err=%v stdout=%q stderr=%q, want the pinned download", reported, err, stdout, stderr)
				}
			}
		})
	}
}

// Every installer takes its directory from ci_install_dir, which refuses a
// planted path and keeps the directory the job user's own.
func TestCIInstallDir_RefusesAPlantedDirectory(t *testing.T) {
	t.Parallel()

	temp := t.TempDir()
	target := t.TempDir()

	if err := os.Symlink(target, filepath.Join(temp, "linked-bin")); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(temp, "file-bin"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tool := range []string{"linked", "file"} {
		if _, stderr, err := runSourcedScript(t, "install-common.sh", "ci_install_dir "+tool, map[string]string{"CI_TEMP_DIR": "", "RUNNER_TEMP": temp}); err == nil || !strings.Contains(stderr, "not a real directory") {
			t.Errorf("%s: err = %v, stderr %q; want a refusal", tool, err, stderr)
		}
	}

	stdout, stderr, err := runSourcedScript(t, "install-common.sh", "ci_install_dir tool", map[string]string{"CI_TEMP_DIR": "", "RUNNER_TEMP": temp})
	if err != nil || stdout != filepath.Join(temp, "tool-bin") {
		t.Fatalf("ci_install_dir = %q, %v; stderr %q", stdout, err, stderr)
	}

	if info, err := os.Lstat(stdout); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("install directory %v, %v; want a 0700 directory", info, err)
	}
}
