// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const consumerSignerJob = "sign-and-publish"
const externalCaller = ".forgejo/workflows/release-workflow.yml"

// FileReleaseMode selects the release policy and package publication trial.
type FileReleaseMode string

// Supported external consumer release modes.
const (
	StableFiles     FileReleaseMode = "stable"
	DraftFiles      FileReleaseMode = "draft"
	PrereleaseFiles FileReleaseMode = "prerelease"
	NPMPackages     FileReleaseMode = "npm"
	DistroPackages  FileReleaseMode = "distro"
)

// DualLinuxGoName reads only explicit inputs from the frozen source. The
// opt-in trial does not infer defaults or interpret consumer build scripts.
func (c ExternalConsumer) DualLinuxGoName(t *testing.T) string {
	t.Helper()
	doc, _ := c.workflowFile(t, ".forge-ci/artifacts.yml")
	artifacts, _ := doc["artifacts"].([]any)
	if len(artifacts) != 1 {
		t.Fatal("expected a single Go artifact")
	}
	entry, _ := artifacts[0].(map[string]any)
	config, _ := entry["config"].(map[string]any)
	name, _ := entry["name"].(string)
	if entry["project-type"] != "go" || config["build-mode"] != "artifact-first" ||
		name == "" || strings.ContainsAny(name, `/\`) || config["binary-name"] != name ||
		config["platforms"] != "linux/amd64,linux/arm64" && config["platforms"] != "linux/arm64,linux/amd64" {
		t.Fatal("expected an artifact-first Go command with matching name and binary-name and explicit linux/amd64,linux/arm64 platforms")
	}

	return name
}

// StageFileRelease keeps the reviewed source and build, but never delegates
// signing, job permissions or workflow triggers to the submitted checkout.
func (c ExternalConsumer) StageFileRelease(t *testing.T, driver ForgeDriver, layer PublishedLayer, files map[string]string, mode FileReleaseMode) ExternalConsumer {
	t.Helper()
	c.ReleaseMode = mode
	c.git(t, "read-tree", c.source)
	config, _ := c.workflowFile(t, ".forge-ci/artifacts.yml")
	c.Packages = c.packageNames(t, config, driver.Name(), mode)
	paths := c.git(t, "ls-tree", "-rz", "--name-only", c.source, "--", ".forgejo/workflows", ".github/workflows", ".gitea/workflows", ".gitlab-ci.yml")
	for file := range strings.SplitSeq(paths, "\x00") {
		if file != "" {
			c.git(t, "update-index", "--force-remove", "--", file)
		}
	}
	switch driver.(type) {
	case *ForgejoDriver:
		c.Workflow = "release-workflow.yml"
		files[externalCaller] = c.releaseCaller(t, layer, files[externalCaller], mode)
	case *GitLabDriver:
		c.stageGitLabRelease(t, files, mode)
	default:
		t.Fatal(ErrUnsupported)
	}
	for path, body := range files {
		c.put(t, path, "100644", body)
	}
	c.Main = c.git(t, "commit-tree", c.git(t, "write-tree"), "-m", "feat: release reviewed consumer "+c.source, "-m", consumerSignOff)

	return c
}

func (c ExternalConsumer) stageGitLabRelease(t *testing.T, files map[string]string, mode FileReleaseMode) {
	t.Helper()
	if mode != StableFiles && mode != NPMPackages && mode != DistroPackages {
		t.Fatal(ErrUnsupported)
	}
	// Disable implicit Auto DevOps on the seed push, before the independent
	// release component is pinned as the project configuration.
	files[".gitlab-ci.yml"] = "workflow:\n  rules:\n    - when: never\nseed:\n  script: exit 1\n"
	for _, path := range []string{".gitlab/check-release.sh", ".gitlab/build-release.sh"} {
		fileMode, _, _ := strings.Cut(c.git(t, "ls-tree", c.source, "--", path), " ")
		if fileMode != "100644" && fileMode != "100755" {
			t.Fatalf("missing regular consumer script %s", path)
		}
	}
}

func (c ExternalConsumer) releaseCaller(t *testing.T, layer PublishedLayer, template string, mode FileReleaseMode) string {
	t.Helper()
	source, _ := c.workflowFile(t, externalCaller)
	jobs, _ := source["jobs"].(map[string]any)
	build, _ := jobs["build"].(map[string]any)
	steps, _ := build["steps"].([]any)
	var trusted map[string]any
	if err := yaml.Unmarshal([]byte(template), &trusted); err != nil || len(steps) == 0 {
		t.Fatal("expected a file release caller with a consumer build job")
	}
	bindReleaseSteps(t, steps, layer)
	trustedJobs, _ := trusted["jobs"].(map[string]any)
	c.configureReleaseJobs(t, trustedJobs, layer, mode)
	target, _ := trustedJobs["build"].(map[string]any)
	outputs, _ := target["outputs"].(map[string]any)
	if outputs["dist-digest"] != "${{ steps.dist.outputs.digest }}" {
		t.Fatal("missing trusted release digest output")
	}
	id := releaseUploadID(steps, layer)
	if id == "" {
		t.Fatal("expected one unconditional pinned upload-dist with a unique step ID")
	}
	outputs["dist-digest"] = "${{ steps." + id + ".outputs.digest }}"
	target["steps"] = steps
	delete(target, "env")
	if env, ok := build["env"]; ok {
		target["env"] = env
	}
	if strings.Contains(strings.ToLower(consumerYAML(t, target)), "secrets") {
		t.Fatal("consumer build requires a key-free dist handoff")
	}

	return consumerYAML(t, trusted)
}

func bindReleaseSteps(t *testing.T, steps []any, layer PublishedLayer) {
	t.Helper()
	var pin consumerPin
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatal("invalid consumer build step")
		}
		if _, uses := step["uses"]; uses {
			if !pin.bind(t, step, layer) {
				t.Fatal("external build actions must be pinned forge-ci actions")
			}
			if inputs, ok := step["with"].(map[string]any); ok {
				delete(inputs, "mise-github-token")
			}
		}
	}
}

var releaseStepID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// Keep the trusted job output and signer contract. Only the producer's
// step ID comes from the consumer, never its output expression.
func releaseUploadID(steps []any, layer PublishedLayer) string {
	action := layer.WebBaseURL + "/" + layer.OwnerRepo + "/.forgejo/actions/upload-dist@" + layer.SHA
	seen := make(map[string]bool)
	var upload string
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		id, _ := step["id"].(string)
		if _, named := step["id"]; named {
			key := strings.ToLower(id)
			if !releaseStepID.MatchString(id) || seen[key] {
				return ""
			}
			seen[key] = true
		}
		if step["uses"] != action {
			continue
		}
		if upload != "" || id == "" || !requiredDistUpload(step) {
			return ""
		}
		upload = id
	}

	return upload
}

func requiredDistUpload(step map[string]any) bool {
	for _, field := range []string{"if", "continue-on-error", "run"} {
		if _, ok := step[field]; ok {
			return false
		}
	}
	inputs, _ := step["with"].(map[string]any)
	name, specified := inputs["artifact-name"]

	return !specified || name == "build-dist"
}

func (c ExternalConsumer) configureReleaseJobs(t *testing.T, trustedJobs map[string]any, layer PublishedLayer, mode FileReleaseMode) {
	t.Helper()
	switch mode {
	case StableFiles:
	case NPMPackages:
		image, _ := releaseJobInputs(t, trustedJobs, draftProducer)["runtime-image-node"].(string)
		if image == "" {
			t.Fatal("missing trusted npm image")
		}
		addNPMJobs(trustedJobs, layer, image, c.Packages)
	case DistroPackages:
		for _, job := range []string{draftProducer, consumerSignerJob} {
			releaseJobInputs(t, trustedJobs, job)["sign-distro-packages"] = "true"
		}
	case DraftFiles:
		releaseJobInputs(t, trustedJobs, consumerSignerJob)["release-draft"] = "true"
	case PrereleaseFiles:
		for _, job := range []string{draftProducer, consumerSignerJob} {
			releaseJobInputs(t, trustedJobs, job)["release-policy"] = "stable-prerelease"
		}
	default:
		t.Fatal(ErrUnsupported)
	}
}

func releaseJobInputs(t *testing.T, trustedJobs map[string]any, job string) map[string]any {
	t.Helper()
	call, _ := trustedJobs[job].(map[string]any)
	with, _ := call["with"].(map[string]any)
	if with == nil {
		t.Fatalf("missing trusted inputs for %s", job)
	}

	return with
}

// PushFileRelease seeds just the root commit; the request is signed later,
// from a new checkout after the operator has admitted this exact tree.
func (d *labDriver) PushFileRelease(ctx context.Context, repo Repo, consumer ExternalConsumer) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if repo.ObjectFormat != consumer.format || !matchesFormat(consumer.Main, consumer.format) {
		return fmt.Errorf("consumer release revision: %w", ErrVerification)
	}

	return d.git(ctx, consumer.dir, "push", "--no-follow-tags", repo.CloneURL, consumer.Main+":refs/heads/main")
}
