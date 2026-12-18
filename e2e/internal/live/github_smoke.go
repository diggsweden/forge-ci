// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v91/github"
)

// SmokeWorkflow is the fixed workflow installed by hosted init.
const SmokeWorkflow = "forge-ci-hosted-smoke.yml"

// CheckSmokeRepo distinguishes public from internal as well as private lenders.
func (d *GitHubDriver) CheckSmokeRepo(ctx context.Context, repo Repo, public bool) error {
	current, resp, err := d.client.API().Repositories.GetByID(ctx, repo.ID)
	if err != nil {
		return smokeDiscoveryError("lender-api", resp)
	}
	if !matchesSmokeRepo(current, repo, d.client.Organization().ID, public) {
		return fmt.Errorf("hosted smoke stage=lender-identity: %w", ErrVerification)
	}

	return nil
}

func matchesSmokeRepo(current *github.Repository, repo Repo, ownerID int64, public bool) bool {
	visibility := "private"
	if public {
		visibility = "public"
	}

	return matchesGitHubRepo(current, repo, ownerID, !public) &&
		current.GetDefaultBranch() == "main" && current.GetVisibility() == visibility
}

// Actions can lag the first push. Only a missing registration is pending;
// the CLI independently revalidates the branch, bytes and registration.
func waitSmokeWorkflow(ctx context.Context, api *github.Client, repo Repo, head string) error {
	const path = ".github/workflows/" + SmokeWorkflow
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	file, _, resp, err := api.Repositories.GetContents(ctx, repo.Owner, repo.Name, path, &github.RepositoryContentGetOptions{Ref: head})
	if err != nil || !githubSourceFileAt(file, path) {
		return smokeDiscoveryError("workflow-contents", resp)
	}

	err = observeLab(ctx, func() (bool, error) {
		workflow, response, lookupErr := api.Actions.GetWorkflowByFileName(ctx, repo.Owner, repo.Name, SmokeWorkflow)
		if githubAbsent(response, lookupErr) {
			return false, nil
		}
		if lookupErr != nil {
			return false, smokeDiscoveryError("workflow-registration", response)
		}
		if workflow.GetID() <= 0 || workflow.GetPath() != path || workflow.GetState() != "active" {
			return false, fmt.Errorf("hosted smoke stage=workflow-identity: %w", ErrVerification)
		}

		return true, nil
	})
	if ctx.Err() != nil {
		return fmt.Errorf("hosted smoke stage=workflow-registration: %w", ctx.Err())
	}

	return err
}

func smokeDiscoveryError(stage string, resp *github.Response) error {
	if resp != nil && resp.Response != nil {
		return fmt.Errorf("hosted smoke stage=%s HTTP %d: %w", stage, resp.StatusCode, ErrVerification)
	}

	return fmt.Errorf("hosted smoke stage=%s: %w", stage, ErrVerification)
}

// DispatchSmoke uses the exact scratch repository created by this session.
// A lost response must never cause a second workflow dispatch.
func (d *GitHubDriver) DispatchSmoke(ctx context.Context, repo Repo, binary, dir, head, target string, public bool) ([]byte, error) {
	if err := waitSmokeWorkflow(ctx, d.client.API(), repo, head); err != nil {
		return nil, err
	}
	if err := d.CheckSmokeRepo(ctx, repo, public); err != nil {
		return nil, err
	}

	return d.hostedCLI(ctx, binary, dir, "dispatch", "--lender-repository", repo.Owner+"/"+repo.Name,
		"--lender-repository-id", strconv.FormatInt(repo.ID, 10), "--commit", head, "--target", target)
}

// FetchSmoke reads the original receipt; the session token never enters Actions.
func (d *GitHubDriver) FetchSmoke(ctx context.Context, binary, dir string) ([]byte, error) {
	return d.hostedCLI(ctx, binary, dir, "fetch", "--receipt", "dispatch.json", "--wait", "10m", "--output", "artifact.zip")
}

// SmokeFailureInventory reads only metadata, including failed jobs which
// RunInventory deliberately rejects. An unavailable list is not an empty list.
func (d *GitHubDriver) SmokeFailureInventory(ctx context.Context, repo Repo, id int64, head, request, label string, public bool) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	run, err := d.SmokeRun(ctx, repo, id, public)
	if err != nil {
		return "run=unavailable"
	}
	if run.GetRepository().GetID() != repo.ID || run.GetID() != id || run.GetHeadSHA() != head || run.GetRunAttempt() != 1 {
		return "run=identity-or-attempt-mismatch"
	}
	state := fmt.Sprintf("completed=%t success=%t title_match=%t", run.GetStatus() == githubCompleted,
		run.GetConclusion() == conclusionSuccess, run.GetDisplayTitle() == "Forge CI hosted smoke "+request)

	return state + " " + smokeLists(ctx, d.client.API().Actions, repo, id, head, request, label)
}

func smokeLists(ctx context.Context, actions *github.ActionsService, repo Repo, id int64, head, request, label string) string {
	opts := &github.ListOptions{PerPage: 2}
	jobInfo, artifactInfo := "jobs=unavailable", "artifacts=unavailable"
	jobs, resp, err := actions.ListWorkflowJobsAttempt(ctx, repo.Owner, repo.Name, id, 1, opts)
	if err == nil && completeGitHubJobs(jobs, resp) {
		jobInfo = fmt.Sprintf("jobs=%d", len(jobs.Jobs))
		if len(jobs.Jobs) == 1 && jobs.Jobs[0] != nil {
			jobInfo += smokeJobInfo(jobs.Jobs[0], id, head, label)
		}
	}
	items, resp, err := actions.ListWorkflowRunArtifacts(ctx, repo.Owner, repo.Name, id, opts)
	if err == nil && completeGitHubArtifacts(items, resp) {
		artifactInfo = fmt.Sprintf("artifacts=%d", len(items.Artifacts))
		if len(items.Artifacts) == 1 && items.Artifacts[0] != nil {
			artifactInfo += smokeArtifactInfo(items.Artifacts[0], request)
		}
	}

	return jobInfo + " " + artifactInfo
}

func smokeJobInfo(job *github.WorkflowJob, id int64, head, label string) string {
	return fmt.Sprintf(" job_id=%d terminal_match=%t job_success=%t name_match=%t hosted_group=%t label_match=%t",
		job.GetID(), terminalGitHubJob(job, id, 1, head), job.GetConclusion() == conclusionSuccess,
		job.GetName() == "Forge CI hosted artifact round trip", job.GetRunnerGroupName() == "GitHub Actions",
		len(job.Labels) == 1 && job.Labels[0] == label)
}

func smokeArtifactInfo(item *github.Artifact, request string) string {
	return fmt.Sprintf(" artifact_id=%d artifact_name_match=%t bytes=%d unexpired=%t sha256_present=%t",
		item.GetID(), item.GetName() == "hosted-smoke-"+request, item.GetSizeInBytes(),
		item.Expired != nil && !item.GetExpired(), strings.HasPrefix(item.GetDigest(), "sha256:"))
}

// SmokeRun reads the dispatch from the same scratch repository.
func (d *GitHubDriver) SmokeRun(ctx context.Context, repo Repo, id int64, public bool) (*github.WorkflowRun, error) {
	if err := d.CheckSmokeRepo(ctx, repo, public); err != nil {
		return nil, err
	}
	run, _, err := d.client.API().Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)

	return run, err
}

func (d *GitHubDriver) hostedCLI(ctx context.Context, binary, dir, verb string, args ...string) ([]byte, error) {
	// #nosec G204 -- frozen local CLI, test-owned arguments, token only on stdin.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, binary, append([]string{"hosted", verb, "--token-file", "-"}, args...)...)
	cmd.Dir, cmd.Env = dir, []string{githubNoColor}
	cmd.Stdin = strings.NewReader(d.doc.Token)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr smokeOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	defer clear(stdout.data[:])
	defer clear(stderr.data[:])
	out, diagnostics := stdout.data[:stdout.n], stderr.data[:stderr.n]
	if bytes.Contains(out, []byte(d.doc.Token)) || bytes.Contains(diagnostics, []byte(d.doc.Token)) {
		return nil, fmt.Errorf("credential in hosted %s output: %w", verb, ErrVerification)
	}
	if stdout.overflow || stderr.overflow {
		return nil, fmt.Errorf("hosted %s output exceeded 16 KiB: %w", verb, ErrVerification)
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, fmt.Errorf("hosted %s process failed: %w", verb, ErrVerification)
		}

		return nil, fmt.Errorf("hosted %s: exit status %d, stage=%s%s: %w", verb, exit.ExitCode(), smokeFailureStage(diagnostics), smokeFailureStatus(diagnostics), ErrVerification)
	}

	return bytes.Clone(out), nil
}

// Keep draining even when a broken CLI exceeds the receipt budget.
type smokeOutput struct {
	data     [16 << 10]byte
	n        int
	overflow bool
}

func (o *smokeOutput) Write(p []byte) (int, error) {
	n := copy(o.data[o.n:], p)
	o.n += n
	o.overflow = o.overflow || n != len(p)

	return len(p), nil
}

func smokeFailureStatus(diagnostics []byte) string {
	for _, status := range []string{"401", "403", "404", "409", "422", "429", "500", "502", "503", "504"} {
		if bytes.Contains(diagnostics, []byte("GitHub HTTP "+status+":")) {
			return " HTTP " + status
		}
	}
	if bytes.Contains(diagnostics, []byte("context deadline exceeded")) {
		return " timeout"
	}

	return ""
}

// Report only fixed categories. Never forward a CLI line, URL or path.
func smokeFailureStage(diagnostics []byte) string {
	for _, marker := range []struct{ text, stage string }{
		{"no exact run receipt", "dispatch-unconfirmed"},
		{"write receipt for run", "receipt-write"},
		{"read lender repository", "lender-api"},
		{"lender repository identity or state", "lender-identity"},
		{"read lender default branch", "branch-api"},
		{"exact lender default-branch commit", "branch-identity"},
		{"lender default branch is not the reviewed commit", "branch-identity"},
		{"read lender workflow", "workflow-contents"},
		{"lender workflow is not a bounded regular file", "workflow-integrity"},
		{"lender workflow does not match the reviewed bytes", "workflow-integrity"},
		{"read registered lender workflow", "workflow-registration"},
		{"lender workflow is not active", "workflow-state"},
		{"generate hosted request ID", "request-id"},
		{"dispatch receipt", "receipt"},
		{"waiting for exact run", "wait"},
		{"read exact run", "run-api"},
		{"different run or a rerun", "run-identity"},
		{"completed run is not", "run-verification"},
		{"read run jobs", "jobs-api"},
		{"one successful job", "job-verification"},
		{"read run artifacts", "artifacts-api"},
		{"exactly one artifact", "artifact-count"},
		{"run artifact lacks", "artifact-metadata"},
		{"approved HTTPS artifact location", "download-location"},
		{"artifact download", "download"},
		{"unexpected content encoding", "download-encoding"},
		{"declared size and SHA-256", "download-integrity"},
		{"ZIP", "archive"},
		{"smoke evidence does not match", "runner-evidence"},
		{"smoke binary does not match", "binary"},
		{"artifact destination", "destination"},
		{"save verified result", "save"},
	} {
		if bytes.Contains(diagnostics, []byte(marker.text)) {
			return marker.stage
		}
	}

	return "unknown"
}
