// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// ForgejoRuntimeBuilder prefers the rootless Buildah pool. Compose and
// DinD publish their privileged runner without a job profile.
func ForgejoRuntimeBuilder(ep labcontract.Endpoint) (labcontract.RunnerPool, error) {
	for _, profile := range []labcontract.JobProfile{labcontract.JobProfileNestedContainer, labcontract.JobProfilePrivileged} {
		if pool, ok := ep.Runners.Profile(labcontract.RolePrivileged, labcontract.LinuxAMD64, profile); ok {
			return runtimeBuildPool(pool)
		}
	}
	for _, backend := range []labcontract.JobBackend{labcontract.JobBackendPodman, labcontract.JobBackendDinD} {
		key := labcontract.PoolKey{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobBackend: backend}
		if pool, ok := ep.Runners.Lookup(key); ok {
			return runtimeBuildPool(pool)
		}
	}

	return labcontract.RunnerPool{}, fmt.Errorf("no linux/amd64 Forgejo Buildah pool: %w", ErrMissingInput)
}

func runtimeBuildPool(pool labcontract.RunnerPool) (labcontract.RunnerPool, error) {
	if !pool.Exclusive || len(pool.Tags) == 0 {
		return labcontract.RunnerPool{}, fmt.Errorf("runtime builds require exclusive runner labels: %w", ErrMissingInput)
	}

	return pool, nil
}

// RetryRuntimePromotion retries only the base promotion in the verified
// matrix. GitLab must retain every original job, including the first promote.
func (d *GitLabDriver) RetryRuntimePromotion(ctx context.Context, t *testing.T, run RunResult, builder int64, targets []string) (int64, error) {
	t.Helper()
	const promote = "Runtime promote: [base]"
	before, err := d.runtimeJobs(ctx, run, builder, targets)
	if err != nil {
		return 0, err
	}
	for _, target := range targets {
		job := before[runtimeBuildJob(target)]
		if size := job.ArtifactsFile.Size; size > 0 {
			t.Logf("runtime target=%s job=%d archive_bytes=%d", target, job.ID, size)
		}
	}
	first, ok := before[promote]
	if !ok {
		return 0, ErrVerification
	}
	project := d.projectURL(run.Repo)
	retry, err := d.retryAndWait(ctx, project, run, first.ID, promote)
	if err != nil {
		return 0, err
	}
	history, err := d.runtimeJobHistory(ctx, run)
	if err != nil {
		return 0, err
	}

	return retry, verifyRuntimeRetry(before, history, first, retry, builder)
}

func verifyRuntimeRetry(before map[string]handoffJob, history []handoffJob, first handoffJob, retry, builder int64) error {
	i := slices.IndexFunc(history, func(job handoffJob) bool { return job.ID == retry })
	if i < 0 || history[i].Name != first.Name || history[i].Runner.ID == builder || !history[i].ranOn(slices.Sorted(slices.Values(first.Tags))) {
		return fmt.Errorf("unverified runtime promotion retry %d: %w", retry, ErrVerification)
	}

	return verifyRuntimeOriginals(before, slices.Delete(history, i, i+1), retry)
}

func verifyRuntimeOriginals(before map[string]handoffJob, history []handoffJob, retry int64) error {
	originals, err := pipelineJobIndex(history)
	if err != nil {
		return err
	}
	if !maps.EqualFunc(before, originals, func(a, b handoffJob) bool {
		return a.ID == b.ID && a.ID != retry && a.Runner.ID == b.Runner.ID && b.ranOn(slices.Sorted(slices.Values(a.Tags)))
	}) {
		return fmt.Errorf("original runtime jobs changed after promotion: %w", ErrVerification)
	}

	return nil
}

func (d *GitLabDriver) runtimeJobHistory(ctx context.Context, run RunResult) ([]handoffJob, error) {
	project := d.projectURL(run.Repo)
	if err := d.verifyEmpty(ctx, project+"/pipelines/"+run.ID+"/bridges"); err != nil {
		return nil, err
	}

	return d.pipelineJobs(ctx, project, run.ID, run.HeadSHA)
}

func (d *GitLabDriver) runtimeJobs(ctx context.Context, run RunResult, builder int64, targets []string) (map[string]handoffJob, error) {
	current, err := d.ProjectBuildahRunner(ctx, run.Repo)
	if err != nil {
		return nil, err
	}
	if current != builder {
		return nil, fmt.Errorf("runtime builder registration changed from %d to %d: %w", builder, current, ErrVerification)
	}
	history, err := d.runtimeJobHistory(ctx, run)
	if err != nil {
		return nil, err
	}
	jobs, err := pipelineJobIndex(history)
	if err != nil {
		return nil, err
	}

	return jobs, runtimeAssignments(jobs, targets, builder, restrictedRunnerTags(d.endpoint), BuildahTags(d.endpoint))
}

func runtimeAssignments(jobs map[string]handoffJob, targets []string, builder int64, ordinary, build []string) error {
	if ordinary == nil || len(build) == 0 || builder <= 0 {
		return ErrMissingInput
	}
	ordinary = slices.Sorted(slices.Values(ordinary))
	build = slices.Sorted(slices.Values(build))
	want, err := runtimeJobRoutes(targets)
	if err != nil {
		return err
	}
	for name, privileged := range want {
		job := jobs[name]
		tags := ordinary
		if privileged {
			tags = build
		}
		if !job.ranOn(tags) || (job.Runner.ID == builder) != privileged {
			return fmt.Errorf("%s: status=%q runner=%d, want tags %v privileged=%t (builder=%d): %w",
				name, job.Status, job.Runner.ID, tags, privileged, builder, ErrVerification)
		}
	}
	if len(jobs) != len(want) {
		return fmt.Errorf("runtime pipeline has %d jobs, expected %d: %w", len(jobs), len(want), ErrVerification)
	}

	return nil
}

func runtimeBuildJob(target string) string { return "Runtime build amd64: [amd64, " + target + "]" }

func runtimeJobRoutes(targets []string) (map[string]bool, error) {
	if len(targets) == 0 {
		return nil, ErrMissingInput
	}
	want := map[string]bool{"Runtime plan": false, "Runtime verify plan": false}
	for _, target := range targets {
		name := runtimeBuildJob(target)
		if target == "" || want[name] {
			return nil, fmt.Errorf("invalid runtime target %q: %w", target, ErrVerification)
		}
		want[name] = true
		suffix := ": [" + target + "]"
		if target == "android" {
			suffix = " android" + suffix
		}
		want["Runtime publish"+suffix] = false
		want["Runtime sign"+suffix] = false
		want["Runtime promote"+suffix] = false
	}

	return want, nil
}
