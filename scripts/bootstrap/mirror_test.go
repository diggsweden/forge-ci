// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package bootstrap

import (
	"strings"
	"testing"
)

func TestPinnedInstallers_FetchFromSiteWideMirror(t *testing.T) {
	t.Parallel()

	const mirror = "https://mirror.example/generic"

	cases := []pinnedInstallerCase{
		{tool: "trivy", url: "/trivy/v{version}/trivy_{version}_Linux-64bit.tar.gz", entry: "trivy", os: "Linux", arch: "x86_64"},
		{tool: "syft", url: "/syft/v{version}/syft_{version}_linux_amd64.tar.gz", entry: "syft", os: "Linux", arch: "x86_64"},
		{tool: "mise", url: "/mise/v{version}/mise-v{version}-linux-x64", entry: "", os: "Linux", arch: "x86_64"},
		{tool: "jq", url: "/jq/jq-{version}/jq-linux-amd64", entry: "", os: "Linux", arch: "x86_64"},
		{tool: "glab", url: "/glab/v{version}/glab_{version}_linux_amd64.tar.gz", entry: "bin/glab", os: "Linux", arch: "x86_64"},
	}

	for _, testCase := range cases {
		t.Run(testCase.tool, func(t *testing.T) {
			t.Parallel()

			suffix := testCase.url

			for _, variant := range []struct{ name, value string }{
				{"mirror", mirror},
				{"mirror with trailing slash", mirror + "/"},
			} {
				t.Run(variant.name, func(t *testing.T) {
					t.Parallel()

					installer := testCase
					installer.url = mirror + suffix

					for _, mode := range []installerMode{installMatching, installTampered} {
						checkPinnedInstallerWith(t, installer, mode, map[string]string{
							"FORGE_CI_TOOL_MIRROR_BASE_URL": variant.value,
						})
					}
				})
			}
		})
	}
}

func TestInstallMise_HonorsExistingMiseBaseURLFirst(t *testing.T) {
	t.Parallel()

	const (
		siteMirror = "https://mirror.example/generic"
		miseMirror = "https://mise.internal/releases"
	)

	installer := pinnedInstallerCase{
		tool:  "mise",
		url:   miseMirror + "/v{version}/mise-v{version}-linux-x64",
		entry: "",
		os:    "Linux",
		arch:  "x86_64",
	}

	checkPinnedInstallerWith(t, installer, installMatching, map[string]string{
		"FORGE_CI_TOOL_MIRROR_BASE_URL": siteMirror,
		"MISE_RELEASE_BASE_URL":         miseMirror,
	})
}

func TestReleaseBase_RefusesInvalidURLs(t *testing.T) {
	t.Parallel()

	invalid := []string{
		"http://mirror.example/files",
		"https://user:secret@mirror.example/files",
		"https://mirror.example/files?token=secret",
		"https://mirror.example/files#fragment",
		"https://mirror.example/fi les",
		"https:///files",
		"mirror.example/files",
		"file:///tmp/files",
	}

	for _, value := range invalid {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			stdout, stderr, err := runSourcedScript(t, "install-common.sh",
				"ci_release_base syft https://origin.example/releases/download",
				map[string]string{"FORGE_CI_TOOL_MIRROR_BASE_URL": value})
			if err == nil || stdout != "" {
				t.Fatalf("accepted %q: stdout=%q err=%v", value, stdout, err)
			}

			if !strings.Contains(stderr, "FORGE_CI_TOOL_MIRROR_BASE_URL") || strings.Contains(stderr, "secret") {
				t.Errorf("stderr = %q, want variable name without secret value", stderr)
			}
		})
	}
}
