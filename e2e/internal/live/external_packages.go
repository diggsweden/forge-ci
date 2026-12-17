// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const consumerForgejo = "forgejo"

func actionSecretRef(name string) string {
	return "${{ secrets." + name + " }}"
}

func (c ExternalConsumer) npmName(t *testing.T, dir string) string {
	t.Helper()
	if !fs.ValidPath(dir) {
		t.Fatal("expected a relative npm project directory")
	}
	file := path.Join(dir, "package.json")
	mode, _, _ := strings.Cut(c.git(t, "--literal-pathspecs", "ls-tree", c.source, "--", file), " ")
	var manifest struct {
		Name string `json:"name"`
	}
	if mode != "100644" && mode != "100755" ||
		json.Unmarshal([]byte(c.git(t, "cat-file", "blob", c.source+":"+file)), &manifest) != nil ||
		!regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`).MatchString(manifest.Name) {
		t.Fatal("expected a committed npm package name")
	}

	return manifest.Name
}

// Read the reviewed declarations before provisioning. GitLab
// signs distro files but does not support Forgejo's registry declaration.
func (c *ExternalConsumer) packageNames(t *testing.T, config map[string]any, forge string, mode FileReleaseMode) []string {
	t.Helper()
	_, distro := config["distro-packages"]
	if distro != (forge == consumerForgejo && mode == DistroPackages) {
		t.Fatal("distro-packages is required only for Forgejo distro publication")
	}
	artifacts, _ := config["artifacts"].([]any)
	if mode == NPMPackages {
		return c.npmPackageNames(t, artifacts)
	}
	for _, raw := range artifacts {
		entry, _ := raw.(map[string]any)
		targets, _ := entry["publish-to"].([]any)
		if slices.Contains(targets, any("forge-packages")) {
			t.Fatal("forge-packages requires the external npm trial")
		}
	}
	if distro {
		return c.distroPackageNames(t)
	}

	return nil
}

func (c *ExternalConsumer) npmPackageNames(t *testing.T, artifacts []any) []string {
	t.Helper()
	c.NPMDirectories = make(map[string]string, len(artifacts))
	names := make([]string, 0, len(artifacts))
	for _, raw := range artifacts {
		entry, _ := raw.(map[string]any)
		targets, _ := entry["publish-to"].([]any)
		if entry["project-type"] != string(NPMPackages) || len(targets) != 1 || targets[0] != "forge-packages" {
			t.Fatal("expected npm projects publishing to forge-packages")
		}
		dir, ok := entry["working-directory"].(string)
		if !ok && entry["working-directory"] != nil {
			t.Fatal("expected a literal npm project directory")
		}
		name := c.npmName(t, cmp.Or(dir, "."))
		if slices.Contains(names, name) {
			t.Fatalf("duplicate npm package %s", name)
		}
		names = append(names, name)
		c.NPMDirectories[name] = cmp.Or(dir, ".")
	}
	if len(names) == 0 {
		t.Fatal("no npm packages declared")
	}

	return names
}

func (c ExternalConsumer) distroPackageNames(t *testing.T) []string {
	t.Helper()
	packaging, _ := c.workflowFile(t, ".goreleaser.yml")
	project, _ := packaging["project_name"].(string)
	entries, _ := packaging["nfpms"].([]any)
	var names []string
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		name, ok := entry["package_name"].(string)
		name = cmp.Or(name, project)
		if entry == nil || !ok && entry["package_name"] != nil || !regexp.MustCompile(`^[a-z0-9][a-z0-9.+_-]*$`).MatchString(name) {
			t.Fatal("expected a literal GoReleaser package name")
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		t.Fatal("expected GoReleaser nfpms for distro publication")
	}

	return names
}

// Never copy a consumer-provided step into the package-token job. Validate
// the same handoff as the signer and the reviewed coordinate before deploy.
func addNPMJobs(jobs map[string]any, layer PublishedLayer, image string, names []string) {
	base := layer.WebBaseURL + "/" + layer.OwnerRepo + "/.forgejo/actions/"
	setup := map[string]string{"uses": base + "setup-forge-ci@" + layer.SHA}
	check := []any{
		setup,
		map[string]any{
			"shell": "bash",
			"env": map[string]string{
				"DIGEST":            "${{ needs.build.outputs.dist-digest }}",
				"FORGE_CI_PROVIDER": consumerForgejo,
				"PACKAGE_NAMES":     strings.Join(names, "\n"),
				"RELEASE_TAG":       "${{ needs.prepare.outputs.release-tag }}",
			},
			"run": `set -euo pipefail
forge-ci artifact download --name build-dist --dir dist
forge-ci validate dist --dist-dir dist --expected-digest "${DIGEST:?}"
projects=()
while IFS= read -r name; do
  dir="project-${#projects[@]}"
  mkdir "$dir"
  printf '{"name":"%s","version":"%s"}\n' "$name" "${RELEASE_TAG#v}" > "$dir/package.json"
  projects+=(--project-dir "$dir")
done <<< "$PACKAGE_NAMES"
forge-ci publish forge-packages npm-tarballs --dist-dir dist "${projects[@]}"
files=(dist/*.tgz)
for i in "${!files[@]}"; do
  mkdir "publish-$i"
  cp -- "${files[i]}" "publish-$i/"
  forge-ci artifact upload --name "npm-$i" --dir "publish-$i" --if-no-files error --retention-days 1
done`,
		},
	}
	publish := make([]any, 1, 1+len(names))
	publish[0] = setup
	for i := range names {
		publish = append(publish, map[string]any{
			"uses": base + "publish-forge-packages@" + layer.SHA,
			"with": map[string]string{
				"project-type": string(NPMPackages), "artifact-name": "npm-" + strconv.Itoa(i),
				"working-directory": "publish-" + strconv.Itoa(i),
				"npm-tag":           "release.{version}",
				"token":             actionSecretRef("RELEASE_REGISTRY_TOKEN"),
			},
		})
	}
	needs := []string{draftProducer, "build"}
	if _, held := jobs["release-checkpoint"]; held {
		needs = append(needs, "release-checkpoint")
		// Only the dedicated package publisher needs the second grant.
		for _, name := range []string{draftProducer, consumerSignerJob} {
			job, _ := jobs[name].(map[string]any)
			secrets, _ := job["secrets"].(map[string]any)
			delete(secrets, "RELEASE_REGISTRY_TOKEN")
		}
	}
	jobs["check-packages"] = map[string]any{
		fieldName: "Check: packages", "needs": needs,
		"runs-on": "${{ fromJSON(vars.CI_RUNNER_LABEL) }}", "timeout-minutes": 15,
		releaseContainer: map[string]string{"image": image}, "steps": check,
	}
	jobs["publish-package"] = map[string]any{
		fieldName: "Publish: package", "needs": []string{"check-packages", consumerSignerJob},
		"runs-on": "${{ fromJSON(vars.CI_RUNNER_LABEL) }}", "timeout-minutes": 15,
		releaseContainer: map[string]string{"image": image}, "steps": publish,
	}
}

// HasConsumerNPM checks the project registry for the requested npm version.
func (d *GitLabDriver) HasConsumerNPM(ctx context.Context, repo Repo, name, version string) (bool, error) {
	return d.hasPackage(ctx, repo, string(NPMPackages), name, version)
}

// VerifyConsumerNPMJobs requires the publisher in addition to the ordinary
// file-release inventory in the child pipeline.
func (d *GitLabDriver) VerifyConsumerNPMJobs(ctx context.Context, run RunResult) error {
	project, child, err := d.releaseChild(ctx, run.Repo, run, conclusionSuccess)
	if err != nil {
		return err
	}
	jobs, err := d.pipelineJobs(ctx, project, strconv.FormatInt(child, 10), run.HeadSHA)
	if err != nil {
		return err
	}
	if _, err := pipelineJobIndex(jobs); err != nil {
		return err
	}
	tags := restrictedRunnerTags(d.endpoint)
	for i, job := range jobs {
		if job.Name == "Publish: npm packages" && job.ranOn(slices.Sorted(slices.Values(tags))) {
			return checkReleaseJobs(slices.Delete(jobs, i, i+1), tags, BuildTags(d.endpoint, string(NPMPackages)), string(NPMPackages))
		}
	}

	return fmt.Errorf("missing successful npm publisher: %w", ErrVerification)
}

// RemoveConsumerPackage refuses a replaced coordinate even under the lab
// account lock. The caller supplies the ID observed after the signed request.
func (d *ForgejoDriver) RemoveConsumerPackage(ctx context.Context, repo Repo, inventory PackageInventory, id int64) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	row, ok := inventory[id]
	if !ok || id <= 0 || row.ID != id || repo.Owner != d.endpoint.Owner() {
		return ErrVerification
	}
	pkg := d.ownerPackage(repo, row.Type, row.Name, row.Version)
	var current packageIdentity
	if err := labGetJSON(ctx, d.client, pkg.endpoint, &current); err != nil {
		return err
	}
	if current != row {
		return ErrVerification
	}

	return pkg.Remove(ctx)
}
