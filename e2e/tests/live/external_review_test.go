// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

type externalReview struct {
	consumer live.ExternalConsumer
	policy   live.Repo
	sha      string
}

// Keep the MR's workflow rules and stages in a separate immutable include.
// Neither the release nor the review reads configuration from the consumer ref.
func (review externalReview) withMRGate(ctx context.Context, t *testing.T, gl *live.GitLabDriver, release string) string {
	t.Helper()
	gate := auxRepo(ctx, t, gl, "review")
	sha, err := gl.PushTree(ctx, gate, t.TempDir(), live.Trigger{Kind: live.TriggerPush, Overlays: map[string]string{"review.yml": review.consumer.Policy}})
	if err != nil {
		t.Fatal(err)
	}

	return externalReviewPolicy(release, gate, sha)
}

func externalReviewPolicy(release string, gate live.Repo, sha string) string {
	return release + fmt.Sprintf(`    rules:
      - if: '$CI_PIPELINE_SOURCE == "push"'
  - project: %q
    ref: %q
    file: /review.yml
    rules:
      - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
`, gate.Owner+"/"+gate.Name, sha)
}

func TestOfflineExternalReview_PolicyRoutes(t *testing.T) {
	layer := live.PublishedLayer{Host: "lab.invalid", OwnerRepo: "lab/engine", SHA: strings.Repeat("a", 40), RunnerTags: []string{"lab"}}
	in := releaseInputs{releaseOptions: releaseOptions{external: true}, layer: layer, kind: "go", registry: "registry.invalid", publication: "lab/packages"}
	gate := live.Repo{Owner: "lab", Name: "review"}
	sha := strings.Repeat("b", 40)
	body := externalReviewPolicy(in.gitlab(live.Repo{Owner: "lab", Name: "app"}, "test signer"), gate, sha)
	var policy struct {
		Include []struct {
			Component string `yaml:"component"`
			Project   string `yaml:"project"`
			Ref       string `yaml:"ref"`
			File      string `yaml:"file"`
			Rules     []struct {
				If string `yaml:"if"`
			} `yaml:"rules"`
		} `yaml:"include"`
	}
	if err := yaml.Unmarshal([]byte(body), &policy); err != nil || len(policy.Include) != 2 {
		t.Fatalf("expected release and review routes: %v", err)
	}
	release, review := policy.Include[0], policy.Include[1]
	if release.Component != "lab.invalid/lab/engine/release@"+layer.SHA || len(release.Rules) != 1 || release.Rules[0].If != `$CI_PIPELINE_SOURCE == "push"` {
		t.Fatal("release component must be restricted to pushes")
	}
	if review.Project != "lab/review" || review.File != "/review.yml" || review.Ref != sha || len(review.Rules) != 1 || review.Rules[0].If != `$CI_PIPELINE_SOURCE == "merge_request_event"` {
		t.Fatal("expected pinned independent MR-only gate")
	}
}

func (review externalReview) check(t *testing.T, gl *live.GitLabDriver, repo live.Repo, layer live.PublishedLayer, final string, private bool) {
	t.Helper()
	ctx := workContext(t)
	if err := gl.ConfirmConsumerPolicy(ctx, repo, review.policy, review.sha); err != nil {
		t.Fatal(err)
	}
	c := review.consumer
	iid, err := gl.OpenReleasedConsumerMR(ctx, repo, c, final)
	if err != nil {
		t.Fatal(err)
	}
	trigger := c.Trigger()
	run, err := gl.WaitForRun(ctx, repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	requireReleasedMR(t, gl, repo, iid, trigger, run)
	var author int64
	if c.ReportsResults() {
		if err = gl.ConsumerChecks(ctx, run, c.Checks, layer.RunnerTags); err != nil {
			t.Fatal(err)
		}
		author = gl.ProvisionReporter(ctx, t, repo, review.policy, review.sha, private)
		first := run.ID
		run, err = gl.RerunConsumerMR(ctx, repo, iid, trigger)
		if err != nil || run.ID == first {
			t.Fatalf("expected new post-release MR pipeline: %v", err)
		}
		requireReleasedMR(t, gl, repo, iid, trigger, run)
	}
	checkConsumerMR(t, ctx, gl, c, run, layer, iid, author)
	if err := gl.ConfirmConsumerPolicy(ctx, repo, review.policy, review.sha); err != nil {
		t.Fatal(err)
	}
	if err := gl.VerifyReleasedBranches(ctx, repo, c, final); err != nil {
		t.Fatal(err)
	}
	t.Logf("post-release MR !%d head=%s main=%s pipeline=%s", iid, c.Head, final, run.ID)
}

func requireReleasedMR(t *testing.T, gl *live.GitLabDriver, repo live.Repo, iid int64, trigger live.Trigger, run live.RunResult) {
	t.Helper()
	if !run.Succeeded() || run.HeadSHA != trigger.HeadSHA {
		t.Fatalf("post-release MR !%d pipeline %s at %s ended %s", iid, run.ID, run.HeadSHA, run.Status)
	}
	status, err := gl.ConsumerMRStatus(workContext(t), repo, iid, trigger, run)
	if err != nil || status != "mergeable" {
		t.Fatalf("post-release MR !%d merge status %q: %v", iid, status, err)
	}
}
