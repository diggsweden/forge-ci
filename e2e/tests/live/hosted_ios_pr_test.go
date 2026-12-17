// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func checkIOSPR(t *testing.T, base, head string) {
	t.Helper()
	for _, dir := range []string{base, head} {
		read := func(name string) string {
			return string(readFixtureBytes(t, filepath.Join(dir, name)))
		}
		var project struct {
			Targets map[string]struct {
				Type     string   `yaml:"type"`
				Platform string   `yaml:"platform"`
				Sources  []string `yaml:"sources"`
			} `yaml:"targets"`
		}
		if err := yaml.Unmarshal([]byte(read("project.yml")), &project); err != nil {
			t.Fatal(err)
		}
		app := project.Targets["HelloTrial"]
		if app.Type != "application" || app.Platform != "iOS" || !slices.Contains(app.Sources, "Sources") ||
			!strings.Contains(read("Sources/HelloTrialApp.swift"), "Text(Greeter.greet(") ||
			!strings.Contains(read(".forge-ci/artifacts.yml"), "project-type: xcode-ios") {
			t.Fatal("expected a native XcodeGen iOS app using the reviewed Swift source")
		}
		policy := read("nanolinter.toml")
		if !strings.Contains(policy, "[detect]\nauto = true") ||
			!strings.Contains(policy, "[verify]\nchecks = [\"secrets\", \"sast\"]") ||
			!strings.Contains(policy, "[policy]\nblock = [\"secrets\"]") {
			t.Fatal("expected the iOS secrets and SAST policy with blocking secrets")
		}
		if strings.Contains(read("Sources/Greeter.swift"), `trimmed.isEmpty ? "world"`) != (dir == head) {
			t.Fatal("expected the empty-name fallback only on the PR head")
		}
	}
}

func TestOfflineGitHubIOSPRRejectsSwiftExecution(t *testing.T) {
	const manifest = `{"version":1,"stage":"pr-quality","result":"success","ran":true,"targets":{"nanolinter":"success","megalinter":"skipped","swift":"success"}}`
	body := artifactZip(t, map[string][]byte{"pr-quality-result.json": []byte(manifest)}, "")
	if verifyPRQuality(body) == nil {
		t.Fatal("accepted Swift execution on a core-only iOS PR")
	}
}
