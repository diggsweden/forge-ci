// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotImages_CollectBindsSharedRepositoryTagsToImages(t *testing.T) {
	t.Parallel()

	const repository = "registry.example.org/team/monorepo"
	repo := initGitRepo(t, nil, nil)
	writeHandoffFile(t, filepath.Join(repo, ".forge-ci/artifacts.yml"), `artifacts:
  - name: backend-api
    project-type: maven
    working-directory: services/backend
  - name: frontend-ui
    project-type: npm
    working-directory: packages/frontend
containers:
  - name: backend-api
    from: [backend-api]
    container-file: services/backend/Containerfile
    tag-suffix: -backend
    platforms: linux/amd64
  - name: frontend-ui
    from: [frontend-ui]
    container-file: packages/frontend/Containerfile
    tag-suffix: -frontend
    platforms: linux/amd64
`)
	gitAt(t, repo, "add", ".forge-ci/artifacts.yml")
	gitAt(t, repo, "commit", "-qm", "declare monorepo images")
	head := gitAt(t, repo, "rev-parse", "HEAD")
	opts := runOpts{dir: repo}
	_, stderr, code := run(t, opts, "container", "snapshot-images", "plan", "--publish",
		"--branch", "snapshot-check", "--source-sha", head, "--image-repository", repository, "--output", "plan.json")
	if code != 0 {
		t.Fatalf("plan exit=%d: %s", code, stderr)
	}

	// Derive the two publisher receipts independently of the generated plan.
	receipt := func(name, suffix, hex string) string {
		tag := "0.0.0-" + suffix + "-snapshot-check-c6eb16d0a31c8827-" + head[:7] + "-snapshot"
		digest := "sha256:" + strings.Repeat(hex, 64)

		return fmt.Sprintf(`{"version":1,"source_sha":%q,"source_branch":"snapshot-check","name":%q,
			"image_repository":%q,"tag":%q,"digest":%q,"ref":%q,"platforms":["linux/amd64"]}`,
			head, name, repository, tag, digest, repository+"@"+digest)
	}
	writeHandoffFile(t, filepath.Join(repo, "snapshot-receipts/backend-api.json"), receipt("backend-api", "backend", "a"))
	frontend := filepath.Join(repo, "snapshot-receipts/frontend-ui.json")
	writeHandoffFile(t, frontend, receipt("frontend-ui", "frontend", "b"))
	collect := func(output string) (string, string, int) {
		return run(t, opts, "container", "snapshot-images", "collect", "--image-plan", "plan.json", "--output", output)
	}
	if _, stderr, code = collect("images.json"); code != 0 {
		t.Fatalf("collect exit=%d: %s", code, stderr)
	}
	var images []struct {
		Name string `json:"name"`
		Ref  string `json:"ref"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(repo, "images.json"))), &images); err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].Name != "backend-api" || images[0].Ref != repository+"@sha256:"+strings.Repeat("a", 64) ||
		images[1].Name != "frontend-ui" || images[1].Ref != repository+"@sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("unexpected collected images: %+v", images)
	}

	writeHandoffFile(t, frontend, receipt("frontend-ui", "backend", "b"))
	_, stderr, code = collect("invalid.json")
	if code == 0 || !strings.Contains(stderr, "snapshot receipt identity differs from plan: frontend-ui") {
		t.Fatalf("frontend with backend tag: exit=%d stderr=%s", code, stderr)
	}
	if fileExists(filepath.Join(repo, "invalid.json")) {
		t.Fatal("collector wrote an inventory with a mismatched tag")
	}
}
