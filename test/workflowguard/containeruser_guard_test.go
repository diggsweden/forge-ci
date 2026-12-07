// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// githubContainerUser is the user a GitHub container job runs forge-ci's
// runtime images as. The runtime images run as nonroot (65532:0), but a
// GitHub job container gets the workspace, the temp and file-command
// directories and HOME as host mounts owned by the runner's user, UID 1001 on
// hosted runners, so the job runs as that UID; group 0 keeps the image's own
// files writable for it. CI_CONTAINER_USER names another runner user; the
// first job of every workflow admits it before a container starts.
const (
	containerUserValue  = "${{ vars.CI_CONTAINER_USER || '1001:0' }}"
	githubContainerUser = "--user " + containerUserValue
)

// TestGitHubContainerJobs_RunAsTheRunnersUser: every container job of the
// GitHub layer and of the demos' GitHub workflows, all in forge-ci's runtime
// images, runs as the runner's user, or it cannot write its own workspace.
func TestGitHubContainerJobs_RunAsTheRunnersUser(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)

	paths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}

	demos, err := filepath.Glob(filepath.Join(root, "test", "live", "fixtures", "consumers", "*", "consumer", "test", "live", "github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}

	containers := 0

	for _, path := range append(paths, demos...) {
		name, _ := filepath.Rel(root, path)

		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		var doc yaml.Node
		if err := yaml.Unmarshal(body, &doc); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}

		jobs := mappingChild(doc.Content[0], "jobs")
		if jobs == nil {
			continue
		}

		for i := 0; i+1 < len(jobs.Content); i += 2 {
			container := mappingChild(jobs.Content[i+1], "container")
			if container == nil {
				continue
			}

			containers++

			if container.Kind != yaml.MappingNode || scalarChild(container, "options") != githubContainerUser {
				t.Errorf("%s job %s: give its container `options: %s`. The runtime images run as nonroot, "+
					"and the job's workspace and HOME belong to the runner's user", name, jobs.Content[i].Value, githubContainerUser)
			}
		}
	}

	if containers < 60 {
		t.Fatalf("found %d GitHub container jobs; the walk, not the tree, is what was measured", containers)
	}
}

// TestContainerUser_IsAdmittedBeforeAnyContainerStarts: the job container's
// --user comes from a repository variable, which the options interpolate
// unquoted. The resolver, which every container job of a reusable workflow
// needs (TestEveryContainerImage_IsAdmittedByTheResolver), and canonical
// delivery's own admission read the same expression and refuse anything but
// a non-root UID in group 0, the arbitrary-UID, GID-0 model a restricted pool
// runs (docs/admin-policy.md, R1).
func TestContainerUser_IsAdmittedBeforeAnyContainerStarts(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)

	for _, gate := range []struct{ workflow, job, step string }{
		{"resolve-forge-ci-bootstrap.yml", "resolve", "Admit the runtime images and the container user"},
		{"canonical-cli-bootstrap.yml", "canonical-admit", "Require explicit administrator selections before starting an image"},
	} {
		var workflow struct {
			Jobs map[string]struct {
				Steps []struct {
					Name string            `yaml:"name"`
					Run  string            `yaml:"run"`
					Env  map[string]string `yaml:"env"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}

		body, err := os.ReadFile(filepath.Join(root, ".github", "workflows", gate.workflow))
		if err != nil {
			t.Fatal(err)
		}

		if err := yaml.Unmarshal(body, &workflow); err != nil {
			t.Fatal(err)
		}

		script := ""

		for _, step := range workflow.Jobs[gate.job].Steps {
			if step.Name == gate.step {
				if step.Env["CONTAINER_USER"] != containerUserValue {
					t.Fatalf("%s %s: CONTAINER_USER = %q, want the expression the container options use, %s", gate.workflow, gate.job, step.Env["CONTAINER_USER"], containerUserValue)
				}

				script = step.Run
			}
		}

		if script == "" {
			t.Fatalf("%s has no step %q in %s", gate.workflow, gate.step, gate.job)
		}

		for user, admitted := range map[string]bool{
			"1001:0": true, "1000660000:0": true,
			"0:0": false, "root": false, "1001": false, "1001:1001": false, "01001:0": false,
			"1001:0 --privileged": false, "1001:0 -v /:/host": false, "": false,
		} {
			cmd := exec.CommandContext(t.Context(), testBash(t), "--noprofile", "--norc", "-c", script)
			cmd.Env = []string{
				"PATH=/usr/bin:/bin", "CONTAINER_USER=" + user, "IMAGES=",
				"ENGINE_REPOSITORY=examplescope/forge-ci", "ENGINE_COMMIT=" + strings.Repeat("a", 40),
				"RUNTIME_IMAGE=ghcr.io/x/forge-ci-runtime-go@sha256:" + strings.Repeat("b", 64),
				"RECEIVE_RUNTIME_IMAGE=ghcr.io/x/forge-ci-runtime-base@sha256:" + strings.Repeat("c", 64),
			}

			out, err := cmd.CombinedOutput()
			if admitted && err != nil {
				t.Errorf("%s refuses CI_CONTAINER_USER %q: %v\n%s", gate.workflow, user, err, out)
			}

			if !admitted && err == nil {
				t.Errorf("%s admits CI_CONTAINER_USER %q", gate.workflow, user)
			}
		}
	}
}
