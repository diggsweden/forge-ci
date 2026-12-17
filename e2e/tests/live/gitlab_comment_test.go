// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestGitLabPR_ResultsComment(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, tags string) {
		t.Helper()
		if os.Getenv("FORGE_CI_E2E_GITLAB_REPORTER") != "1" {
			t.Skip("requires disposable Reporter admission")
		}
		ctx := workContext(t)
		source, private := reviewedConsumer(t)
		image := pinnedImage(t, "NANOLINTER_IMAGE")
		layer := publishedLayerFor(t, suite.session, d)
		c := source.StageCommentSource(t, layer)
		body := fmt.Sprintf(`workflow:
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
include:
  - component: %s/%s/nanolinter@%s
    inputs:
      forge-ci-repository: %q
      server-url: %q
      nanolinter-image: %q
      runner-tags: %s
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.OwnerRepo, layer.WebBaseURL, image, tags)
		policy := auxRepo(ctx, t, d, "comment-policy")
		sha, err := d.PushTree(ctx, policy, t.TempDir(), live.Trigger{Kind: live.TriggerPush, Overlays: map[string]string{"policy.yml": body}})
		if err != nil {
			t.Fatal(err)
		}
		repo := live.NewScratchRepo(ctx, t, d, "comment", c.RepoOpts(private))
		if err = d.PinReleasePolicy(ctx, repo, policy, sha); err != nil {
			t.Fatal(err)
		}
		iid, err := d.OpenConsumerMR(ctx, repo, c, false)
		if err != nil {
			t.Fatal(err)
		}
		trigger := c.Trigger()
		first, err := d.WaitForRun(ctx, repo, trigger)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.ResultsComment(ctx, first, layer, iid, 0); err != nil {
			t.Fatalf("missing-token control: %v", err)
		}
		author := d.ProvisionReporter(ctx, t, repo, policy, sha, private)
		seen := map[string]bool{first.ID: true}
		var note int64
		for range 2 {
			run, err := d.RerunConsumerMR(ctx, repo, iid, trigger)
			if err != nil || seen[run.ID] || run.HeadSHA != c.Head {
				t.Fatalf("expected new pipeline on the same MR head: %v", err)
			}
			seen[run.ID] = true
			id, err := d.ResultsComment(ctx, run, layer, iid, author)
			if err != nil || note != 0 && note != id {
				t.Fatalf("expected one stable Reporter note, previous=%d current=%d: %v", note, id, err)
			}
			note = id
			t.Logf("MR !%d head %s pipeline %s Reporter %d note %d", iid, c.Head, run.ID, author, note)
		}
		if err := d.VerifyDevelopmentRefs(ctx, repo, c.Branches()); err != nil {
			t.Fatal(err)
		}
	})
}
