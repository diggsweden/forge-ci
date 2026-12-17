// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestForgejoPR_RunnerIdentity(t *testing.T) {
	dir := t.TempDir()
	consumerGit(t, dir, "", "init", "-b", "main")
	consumerGit(t, dir, "", "commit", "--allow-empty", "-m", "base")
	base := consumerGit(t, dir, "", "rev-parse", "HEAD")
	consumerGit(t, dir, "", "checkout", "-b", "development")
	canary := filepath.Join(dir, "pr-head.txt")
	if err := os.WriteFile(canary, []byte("consumer head\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	consumerGit(t, dir, "", "add", "pr-head.txt")
	consumerGit(t, dir, "", "commit", "-m", "head")

	const path = ".forgejo/workflows/pullrequest.yml"
	layer := PublishedLayer{WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/engine", SHA: "pin"}
	pr := bindForgejoPR(Repo{Owner: "lab", Name: "app"}, Trigger{
		BaseBranch: "main", Branch: "development",
		Overlays: map[string]string{path: ForgejoLintPR(layer, DefaultGoJobImage, true)},
	})
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Env map[string]string `yaml:"env"`
				Run string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(pr.Overlays[path]), &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["identity"].Steps
	step := steps[len(steps)-1]
	event := map[string]string{
		"${{ forgejo.server_url }}": "https://lab.invalid/", "${{ forgejo.repository }}": "lab/app",
		"${{ forgejo.event_name }}": "pull_request", "${{ forgejo.event.pull_request.base.sha }}": base,
		"${{ forgejo.event.pull_request.base.ref }}": "main", "${{ forgejo.event.pull_request.head.ref }}": "development",
	}
	for _, tc := range []struct {
		name, change string
	}{
		{"matching", ""},
		{"server", "OBSERVED_SERVER"},
		{"repository", "OBSERVED_REPOSITORY"},
		{"event", "OBSERVED_EVENT"},
		{"base", "OBSERVED_BASE_REF"},
		{"head", "OBSERVED_HEAD_REF"},
		{"wrong_canary", "canary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := "consumer head\n"
			if tc.change == "canary" {
				content += "\n"
			}
			if err := os.WriteFile(canary, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			// #nosec G204 -- execute the generated fixture's identity step only.
			cmd := exec.CommandContext(t.Context(), "sh", "-c", step.Run)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
			for key, value := range step.Env {
				if observed, ok := event[value]; ok {
					value = observed
				}
				if key == tc.change {
					value = "wrong"
				}
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			if out, err := cmd.CombinedOutput(); (err == nil) != (tc.change == "") {
				t.Fatalf("unexpected identity result: %v: %s", err, out)
			}
		})
	}
}
