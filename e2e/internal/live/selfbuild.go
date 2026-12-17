// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// SelfBuildSource pins the clean checkout before opening a provider session.
type SelfBuildSource struct {
	dir string
	SHA string
}

// FreezeSelfBuild records the exact HEAD of a clean source checkout.
func FreezeSelfBuild(ctx context.Context, dir string) (SelfBuildSource, error) {
	if !filepath.IsAbs(dir) {
		return SelfBuildSource{}, fmt.Errorf("absolute FORGE_CI_TEST_SOURCE required: %w", ErrMissingInput)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return SelfBuildSource{}, fmt.Errorf("expected a checkout root: %w", err)
	}
	sha, err := cleanLayerHEAD(ctx, dir)
	if err != nil {
		return SelfBuildSource{}, err
	}

	return SelfBuildSource{dir: dir, SHA: sha}, nil
}

// FailedTests reports only names declared by the frozen source. Subtest
// names and surrounding runner output can contain private fixture values.
func (s SelfBuildSource) FailedTests(ctx context.Context, run RunResult) []string {
	if run.HeadSHA != s.SHA || !strings.Contains(run.Details, "--- FAIL: Test") {
		return nil
	}
	// #nosec G204 -- frozen local checkout and commit; no trace input reaches Git.
	names, err := exec.CommandContext(ctx, "git", "-C", s.dir, "grep", "-hoE",
		`^func Test[A-Za-z0-9_]+\(`, s.SHA, "--", "cmd/*_test.go", "docs/*_test.go",
		"internal/*_test.go", "scripts/*_test.go", "test/*_test.go").Output()
	if err != nil {
		return nil
	}

	known := make(map[string]bool)
	for line := range strings.SplitSeq(string(names), "\n") {
		known[strings.TrimSuffix(strings.TrimPrefix(line, "func "), "(")] = true
	}
	var failures []string
	for _, match := range regexp.MustCompile(`--- FAIL: (Test[A-Za-z0-9_]+)[ /]`).FindAllStringSubmatch(run.Details, -1) {
		if known[match[1]] {
			failures = append(failures, match[1])
			delete(known, match[1])
		}
	}

	return failures
}

// Push the original commit, including the native workflow files. PushTree
// would create a new fixture commit and PublishScratchLayer uploads a binary.
func (s SelfBuildSource) push(ctx context.Context, git gitRunner, repo Repo, branch string) error {
	if err := unchangedLayer(ctx, s.dir, s.SHA); err != nil {
		return err
	}

	return git(ctx, s.dir, "push", "--no-follow-tags", repo.CloneURL, s.SHA+":refs/heads/"+branch)
}

func (s SelfBuildSource) dispatch(timeout time.Duration) Trigger {
	return Trigger{Kind: forgejoDispatch, Workflow: "self-pullrequest.yml", HeadSHA: s.SHA, Timeout: timeout}
}

// SelfBuildJob retains the provider identity and outcome, never the raw trace.
type SelfBuildJob struct {
	ID            int64
	Name, Status  string
	FailureReason string
}

// Forgejo can expose a branch before its queued first-push processing
// marks the repository non-empty and sets the default branch.
func (d *ForgejoDriver) waitSelfBuildRepo(ctx context.Context, repo Repo) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	return observeLab(ctx, func() (bool, error) {
		var state struct {
			ID      int64  `json:"id"`
			Empty   *bool  `json:"empty"`
			Default string `json:"default_branch"`
		}
		if err := labGetJSON(ctx, d.client, d.repoURL(repo), &state); err != nil {
			return false, err
		}
		if state.ID != repo.ID || state.Empty == nil {
			return false, ErrVerification
		}

		return !*state.Empty && state.Default == defaultBranch, nil
	})
}

// DispatchSelfBuild waits for the first push to become visible before enabling
// Actions, setting the two job variables and dispatching exactly once.
func (d *ForgejoDriver) DispatchSelfBuild(ctx context.Context, repo Repo, source SelfBuildSource, image, labels string) (RunResult, error) {
	if err := source.push(ctx, d.git, repo, defaultBranch); err != nil {
		return RunResult{}, err
	}
	base := d.repoURL(repo)
	if err := d.waitSelfBuildRepo(ctx, repo); err != nil {
		return RunResult{}, err
	}
	if err := d.waitForHeads(ctx, base+"/branches", map[string]string{defaultBranch: source.SHA}); err != nil {
		return RunResult{}, err
	}
	if err := labSendJSON(ctx, d.client, http.MethodPatch, base, map[string]bool{"has_actions": true}); err != nil {
		return RunResult{}, err
	}
	vars := map[string]string{"CI_RUNNER_LABEL": labels, "FORGE_CI_SELF_BUILD_IMAGE": image}
	if err := d.ConfigureAuth(ctx, repo, nil, vars); err != nil {
		return RunResult{}, err
	}
	trigger := source.dispatch(43 * time.Minute)
	address := base + "/actions/workflows/" + trigger.Workflow + "/dispatches"
	if err := labSendJSON(ctx, d.client, http.MethodPost, address, map[string]string{"ref": defaultBranch}); err != nil {
		return RunResult{}, err
	}
	run, err := d.WaitForRun(ctx, repo, trigger)
	run.Repo, run.HeadSHA = repo, source.SHA

	return run, err
}

// SelfBuildJobs verifies the branch and runner labels before returning job evidence.
func (d *ForgejoDriver) SelfBuildJobs(ctx context.Context, run RunResult, labels []string) ([]SelfBuildJob, error) {
	if err := d.verifyBranches(ctx, d.repoURL(run.Repo), map[string]string{defaultBranch: run.HeadSHA}); err != nil {
		return nil, err
	}
	jobs, err := d.runJobs(ctx, run.Repo, run.ID)
	if err != nil {
		return nil, err
	}
	var executed []SelfBuildJob
	for _, job := range jobs {
		if !job.firstAttempt(run.ID) {
			return nil, ErrVerification
		}
		if job.Status == jobSkipped && job.withheld() {
			continue
		}
		if !job.ran(job.Status, labels) {
			return nil, fmt.Errorf("unexpected self-build task %d on %v: %w", job.ID, job.Labels, ErrVerification)
		}
		executed = append(executed, SelfBuildJob{ID: job.ID, Name: job.Name, Status: job.Status})
	}

	return executed, nil
}

// RequestSelfBuild binds the API pipeline to its returned ID, main and the
// frozen commit. The image is a pipeline input, not a persistent variable.
func (d *GitLabDriver) RequestSelfBuild(ctx context.Context, repo Repo, source SelfBuildSource, image string) (RunResult, error) {
	if err := source.push(ctx, d.git, repo, defaultBranch); err != nil {
		return RunResult{}, err
	}
	project := d.projectURL(repo)
	if err := d.waitForHeads(ctx, project+"/repository/branches", map[string]string{defaultBranch: source.SHA}); err != nil {
		return RunResult{}, err
	}
	variables := []map[string]string{{variableKey: "FORGE_CI_SELF_BUILD_IMAGE", fieldValue: image}}
	if pool, ok := d.endpoint.Runners.Ordinary(labcontract.LinuxAMD64); ok && pool.JobBackend == labcontract.JobBackendKubernetes {
		// Match the gate's two Go workers. The ordinary pool defaults to
		// one CPU and 2 GiB of storage for all three cold build caches.
		variables = append(variables,
			map[string]string{variableKey: "KUBERNETES_CPU_REQUEST", fieldValue: "2"},
			map[string]string{variableKey: "KUBERNETES_CPU_LIMIT", fieldValue: "2"},
			map[string]string{variableKey: "KUBERNETES_EPHEMERAL_STORAGE_REQUEST", fieldValue: "2Gi"},
			map[string]string{variableKey: "KUBERNETES_EPHEMERAL_STORAGE_LIMIT", fieldValue: "8Gi"},
		)
	}
	run, err := d.requestMain(ctx, repo, source.SHA, variables)
	if err == nil && run.Status == gitlabFailed {
		d.addFailedJobLogs(ctx, repo.ID, run.ID, &run)
	}

	return run, err
}

// SelfBuildJobs checks the GitLab pipeline and its assigned jobs.
func (d *GitLabDriver) SelfBuildJobs(ctx context.Context, run RunResult) ([]SelfBuildJob, error) {
	project := d.projectURL(run.Repo)
	jobs, err := d.pipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return nil, err
	}
	var result []SelfBuildJob
	for _, job := range jobs {
		if job.Optional || !job.assignedTo(restrictedRunnerTags(d.endpoint)) {
			return nil, fmt.Errorf("expected a required self-build job on the ordinary route, job %d: %w", job.ID, ErrVerification)
		}
		gate := SelfBuildJob{ID: job.ID, Name: job.Name, Status: job.Status, FailureReason: job.failureCode()}
		result = append(result, gate)
	}

	return result, nil
}
