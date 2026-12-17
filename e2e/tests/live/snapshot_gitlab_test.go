// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestGitLabSnapshot_PublisherScope(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, tags string) {
		t.Helper()
		repo := auxRepo(workContext(t), t, gl, "snapshot-scope")
		body := fmt.Sprintf(`default:
  tags: %s
  image: %s
variables:
  GIT_STRATEGY: empty
build-control:
  script:
    - test "$CI_PIPELINE_SOURCE" = api
    - test "$CI_COMMIT_REF_PROTECTED" = true
    - test -z "${SNAPSHOT_REGISTRY_USER+x}${SNAPSHOT_REGISTRY_PASSWORD+x}"
    - test -z "${KUBERNETES_EPHEMERAL_STORAGE_REQUEST+x}${KUBERNETES_EPHEMERAL_STORAGE_LIMIT+x}"
publisher-control:
  needs: [build-control]
  environment:
    name: snapshot/registry
    action: prepare
  script:
    - test "$SNAPSHOT_REGISTRY_USER" = inert-user
    - test "$SNAPSHOT_REGISTRY_PASSWORD" = inert-canary
    - test "$KUBERNETES_EPHEMERAL_STORAGE_REQUEST" = 2Gi
    - test "$KUBERNETES_EPHEMERAL_STORAGE_LIMIT" = 8Gi
`, tags, pinnedImage(t, "PROBE_IMAGE"))
		run, _ := requestSnapshot(t, gl, repo, t.TempDir(), map[string]string{"README.md": "snapshot control\n"}, body, "inert-user", "inert-canary")
		if err := gl.VerifySnapshotControls(workContext(t), repo, run); err != nil {
			t.Fatal(err)
		}
	})
}

func requestSnapshot(t *testing.T, gl *live.GitLabDriver, repo live.Repo, dir string, files map[string]string, body, user, password string) (live.RunResult, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 25*time.Minute)
	defer cancel()
	base, err := gl.PushTree(ctx, repo, dir, live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: files})
	if err != nil {
		t.Fatal(err)
	}
	head, err := gl.SnapshotSource(ctx, repo, base)
	if err != nil {
		t.Fatal(err)
	}
	sha := pinSnapshotPolicy(ctx, t, gl, repo, body)
	run, err := gl.RequestSnapshot(ctx, repo, base, user, password)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("policy=%s main=%s source=%s pipeline=%s", sha, base, head, run.WebURL)
	if !run.Succeeded() {
		t.Fatalf("requested pipeline: %s; %s", run.Status, gl.SnapshotFailureMarkers(ctx, repo, run))
	}

	return run, head
}

func pinSnapshotPolicy(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo, body string) string {
	t.Helper()
	policy := auxRepo(ctx, t, gl, "snapshot-policy")
	sha, err := gl.PushTree(ctx, policy, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{"policy.yml": body}})
	if err != nil {
		t.Fatal(err)
	}
	if err = gl.PinReleasePolicy(ctx, repo, policy, sha); err != nil {
		t.Fatal(err)
	}

	return sha
}
