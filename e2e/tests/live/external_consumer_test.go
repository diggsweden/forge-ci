// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"cmp"
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// The checkout and full SHA are an operator's explicit choice of trusted
// source to run and visibility to publish it at on the disposable forge.
func reviewedConsumer(t *testing.T) (live.ExternalConsumer, bool) {
	t.Helper()
	source := live.FreezeConsumer(t, requiredEnv(t, "CONSUMER"), requiredEnv(t, "CONSUMER_SHA"))
	visibility := requiredEnv(t, "CONSUMER_VISIBILITY")
	if visibility != "private" && visibility != "public" {
		t.Fatal("CONSUMER_VISIBILITY must be private or public")
	}

	return source, visibility == "private"
}

func TestPR_ExternalConsumer(t *testing.T) {
	if os.Getenv("FORGE_CI_E2E_CONSUMER") == "" {
		t.Skip("set FORGE_CI_E2E_CONSUMER to a trusted checkout for this opt-in trial")
	}
	source, private := reviewedConsumer(t)
	workflow := cmp.Or(os.Getenv("FORGE_CI_E2E_CONSUMER_WORKFLOW"), "pullrequest-workflow.yml")
	image := consumerImage(t)
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			layer := publishedLayerFor(t, session, driver)
			c := source.Stage(t, driver, layer, workflow, image, os.Getenv("FORGE_CI_E2E_NANOLINTER_IMAGE"))
			requireConsumerReporter(t, c)
			ctx := workContext(t)
			repo := live.NewScratchRepo(ctx, t, driver, "external-consumer", c.RepoOpts(private))
			switch d := driver.(type) {
			case *live.ForgejoDriver:
				if err := d.OpenConsumerPR(ctx, repo, c, layer, image); err != nil {
					t.Fatal(err)
				}
				run, err := d.WaitForRun(ctx, repo, c.Trigger())
				if err != nil {
					t.Fatal(err)
				}
				if err = d.VerifyDevelopmentRefs(ctx, repo, c.Branches()); err != nil {
					t.Fatal(err)
				}
				jobs, err := d.ConsumerJobs(ctx, repo, &run, layer.RunnerTags)
				if err != nil {
					t.Fatal(err)
				}
				layerRan := false
				for _, job := range jobs {
					if job.Status == "success" && slices.Contains(c.Checks, job.Name) {
						layerRan = true
					}
				}
				if !run.Succeeded() || !layerRan {
					t.Fatalf("consumer run %s: expected workflow success and a successful layer job; %s", run.ID, run.FailureMarkers())
				}
			case *live.GitLabDriver:
				externalConsumerMR(t, d, c, repo, layer, private)
			}
		})
	}
}

func consumerImage(t *testing.T) string {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_CONSUMER_IMAGE") != "" {
		return pinnedImage(t, "CONSUMER_IMAGE")
	}

	return ""
}

func requireConsumerReporter(t *testing.T, c live.ExternalConsumer) {
	t.Helper()
	if c.ReportsResults() && os.Getenv("FORGE_CI_E2E_GITLAB_REPORTER") != "1" {
		t.Fatal("comment-enabled consumer requires explicit FORGE_CI_E2E_GITLAB_REPORTER=1 admission")
	}
}

func externalConsumerMR(t *testing.T, d *live.GitLabDriver, c live.ExternalConsumer, repo live.Repo, layer live.PublishedLayer, private bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 40*time.Minute)
	defer cancel()
	policy := live.NewScratchRepo(ctx, t, d, "consumer-policy", live.RepoOpts{Private: private})
	sha, err := d.PushTree(ctx, policy, t.TempDir(), live.Trigger{Kind: live.TriggerPush, Overlays: map[string]string{"policy.yml": c.Policy}})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.PinReleasePolicy(ctx, repo, policy, sha); err != nil {
		t.Fatal(err)
	}
	t.Logf("consumer gate %s pinned at %s/%s:%s", c.Workflow, policy.Owner, policy.Name, sha)
	iid, err := d.OpenConsumerMR(ctx, repo, c, true)
	if err != nil {
		t.Fatal(err)
	}
	trigger := c.Trigger()
	failed, err := d.WaitForRun(ctx, repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyConsumerCanary(ctx, failed, c.Checks, layer.RunnerTags); err != nil {
		t.Fatalf("MR !%d pipeline %s did not safely refuse the misplaced canary: %v", iid, failed.ID, err)
	}
	status, err := d.ConsumerMRStatus(ctx, repo, iid, trigger, failed)
	if err != nil || status != "ci_must_pass" {
		t.Fatalf("MR !%d after refusal: %q, want ci_must_pass: %v", iid, status, err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, c.Branches()); err != nil {
		t.Fatal(err)
	}
	var author int64
	if c.ReportsResults() {
		author = d.ProvisionReporter(ctx, t, repo, policy, sha, private)
	}
	passed, err := d.ScopeConsumerCanary(ctx, repo, iid, trigger)
	if err != nil {
		t.Fatal(err)
	}
	if passed.ID == failed.ID || !passed.Succeeded() || passed.HeadSHA != c.Head {
		t.Fatalf("MR !%d rerun %s at %s ended %s", iid, passed.ID, passed.HeadSHA, passed.Status)
	}
	checkConsumerMR(t, ctx, d, c, passed, layer, iid, author)
	status, err = d.ConsumerMRStatus(ctx, repo, iid, trigger, passed)
	if err != nil || status != "mergeable" {
		t.Fatalf("MR !%d after scoped rerun: %q, want mergeable: %v", iid, status, err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, c.Branches()); err != nil {
		t.Fatal(err)
	}
	t.Logf("MR !%d at %s: pipeline %s blocked merge; scoped rerun %s passed checks %v", iid, c.Head, failed.ID, passed.ID, c.Checks)
}

func checkConsumerMR(t *testing.T, ctx context.Context, d *live.GitLabDriver, c live.ExternalConsumer, run live.RunResult, layer live.PublishedLayer, iid, author int64) {
	t.Helper()
	if !run.Succeeded() || run.HeadSHA != c.Head {
		t.Fatalf("MR !%d expected successful pipeline at %s, got %s at %s", iid, c.Head, run.Status, run.HeadSHA)
	}
	if err := d.ConsumerChecks(ctx, run, c.Checks, layer.RunnerTags); err != nil {
		t.Fatal(err)
	}
	if c.ReportsResults() {
		note, err := d.ConsumerResults(ctx, c, run, iid, author)
		if err != nil {
			t.Fatalf("MR !%d pipeline %s results: %v", iid, run.ID, err)
		}
		t.Logf("MR !%d pipeline %s Reporter %d note %d", iid, run.ID, author, note)
	}
}
