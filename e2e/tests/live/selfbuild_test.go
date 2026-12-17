// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"os"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func selfBuildCandidate(t *testing.T) live.SelfBuildSource {
	t.Helper()
	source, err := live.FreezeSelfBuild(workContext(t), os.Getenv("FORGE_CI_TEST_SOURCE"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("native Go gate on unmodified candidate %s", source.SHA)

	return source
}

func TestForgeCI_SelfBuild(t *testing.T) {
	source := selfBuildCandidate(t)
	image := pinnedImage(t, "SELF_BUILD_IMAGE")
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		ep := endpointOf(t, driver)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			// Allow the 40-minute native gate to finish and collect its jobs
			// before the 45-minute work deadline.
			ctx, cancel := context.WithTimeout(workContext(t), 43*time.Minute)
			defer cancel()
			pool, ok := ep.Runners.Ordinary(labcontract.LinuxAMD64)
			if !ok {
				t.Fatal("self-build requires a native amd64 runner")
			}
			opts := live.RepoOpts{Private: true, ObjectFormat: "sha1"}
			switch d := driver.(type) {
			case *live.ForgejoDriver:
				if pool.JobBackend == labcontract.JobBackendKubernetes {
					const profile = labcontract.JobProfileRestrictedV2
					pool, ok = ep.Runners.Profile(labcontract.RoleRestricted, labcontract.LinuxAMD64, profile)
					if !ok || pool.JobBackend != labcontract.JobBackendKubernetes || len(pool.Tags) != 1 || pool.Tags[0] != string(profile) {
						t.Fatal("self-build requires the explicit restricted-v2 Kubernetes route")
					}
				}
				if len(pool.Tags) != 1 {
					t.Fatalf("want one native runner label, got %v", pool.Tags)
				}
				t.Logf("self-build route %s/%s %v", pool.JobBackend, pool.JobProfile, pool.Tags)
				repo := live.NewScratchRepo(ctx, t, d, "self-build", opts)
				run, err := d.DispatchSelfBuild(ctx, repo, source, image, labelsJSON(pool.Tags))
				if err != nil {
					t.Fatal(err)
				}
				jobs, err := d.SelfBuildJobs(ctx, run, pool.Tags)
				checkSelfBuild(t, source, run, jobs, err, "go")
			case *live.GitLabDriver:
				repo := live.NewScratchRepo(ctx, t, d, "self-build", opts)
				run, err := d.RequestSelfBuild(ctx, repo, source, image)
				if err != nil {
					t.Fatal(err)
				}
				jobs, err := d.SelfBuildJobs(ctx, run)
				checkSelfBuild(t, source, run, jobs, err, "self-build")
			default:
				t.Fatalf("unsupported self-build provider %s", driver.Name())
			}
		})
	}
}

func checkSelfBuild(t *testing.T, source live.SelfBuildSource, run live.RunResult, jobs []live.SelfBuildJob, err error, want string) {
	t.Helper()
	if failed := source.FailedTests(workContext(t), run); len(failed) != 0 {
		t.Logf("failed tests in candidate: %q", failed)
	}
	t.Logf("%s/%s at %s: run %s %s %s", run.Repo.Owner, run.Repo.Name, run.HeadSHA, run.ID, run.Conclusion, run.WebURL)
	if err != nil {
		t.Fatalf("read native gate jobs: %v; %s", err, run.FailureMarkers())
	}
	for _, job := range jobs {
		t.Logf("job %d %q: %s", job.ID, job.Name, job.Status)
		if job.FailureReason != "" {
			t.Logf("job %d failure reason: %s", job.ID, job.FailureReason)
		}
	}
	if !run.Succeeded() || len(jobs) != 1 || jobs[0].Name != want || jobs[0].Status != "success" {
		t.Fatalf("expected only the successful %q gate; got %d executed jobs. %s", want, len(jobs), run.FailureMarkers())
	}
}
