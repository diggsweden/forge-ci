// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Keep the harness's independent job expectations aligned with the actual
// release fixtures. The live checks still need the jobs GitLab dispatched.
func TestGitLabReleaseFixtureRoutes(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	for _, kind := range []string{"go", "maven", "npm", "cargo", releaseContainer, releaseBase} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			args := []string{"plan", "gitlab", "release", "--file", "artifacts.yml", "--output", "jobs.yml"}
			fixture := WorkflowSpec{Forge: "gitlab", ProjectType: kind, ArtifactName: "demo", SignMethod: "sigstore"}
			spec := []byte(fixture.renderArtifactsYAML())
			if kind == releaseBase {
				var err error
				spec, err = os.ReadFile("../../../examples/base-images/artifacts.yml")
				if err != nil {
					t.Fatal(err)
				}
				args = append(args, "--base-stages", "base tools+debug:base")
			} else {
				family := map[string]string{"go": "go", "container": "go", "maven": "java", "npm": "node", "cargo": "rust"}[kind]
				args = append(args, "--runtime-image-"+family, "lab.invalid/tool@sha256:"+strings.Repeat("a", 64))
			}
			if err := os.WriteFile(filepath.Join(dir, "artifacts.yml"), spec, 0o600); err != nil {
				t.Fatal(err)
			}
			// #nosec G702 -- operator-supplied test binary and fixed fixture arguments.
			cmd := exec.CommandContext(t.Context(), cli, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("plan: %v: %s", err, out)
			}
			body, err := os.ReadFile(filepath.Join(dir, "jobs.yml"))
			if err != nil {
				t.Fatal(err)
			}
			var plan map[string]yaml.Node
			if err := yaml.Unmarshal(body, &plan); err != nil {
				t.Fatal(err)
			}
			checkPlannedRoutes(t, kind, plan)
		})
	}
}

// The static release-jobs template adds these for either release-images
// or base-stages. They never appear in the CLI's generated child fragment.
func TestGitLabRegistryRoutes(t *testing.T) {
	ordinary := []string{"restricted"}
	for kind, want := range map[string]bool{"go": false, "maven": false, "npm": false, "cargo": false, "container": true, "base": true} {
		routes := releaseRoutes(ordinary, []string{"exclusive"}, kind)
		for _, name := range []string{"Check: registry access", "Promote: images", "Publish: tidy up"} {
			tags, present := routes[name]
			if present != want || present && !slices.Equal(tags, ordinary) {
				t.Errorf("%s: unexpected registry route for %q: present=%t tags=%v", kind, name, present, tags)
			}
		}
	}
}

func checkPlannedRoutes(t *testing.T, kind string, plan map[string]yaml.Node) {
	t.Helper()
	build := []string{"exclusive"}
	routes := releaseRoutes([]string{}, build, kind)
	for name := range plan {
		if strings.HasSuffix(name, "(arm64)") || strings.HasSuffix(name, ", arm64)") {
			continue // excluded by the fixture's empty arm64 tags
		}
		tags, ok := routes[name]
		isBuild := strings.HasPrefix(name, "Build: ") || strings.HasPrefix(name, "Images: base build ")
		if !ok || isBuild != slices.Equal(tags, build) {
			t.Errorf("missing or incorrect route for %q: %v", name, tags)
		}
	}
	for name := range routes {
		generated := strings.HasPrefix(name, "Prepare: version ") || strings.HasPrefix(name, "Images: base") ||
			strings.HasPrefix(name, "Build: ") && name != "Build: release files"
		if _, ok := plan[name]; generated && !ok {
			t.Errorf("harness expects unplanned job %q", name)
		}
	}
}
