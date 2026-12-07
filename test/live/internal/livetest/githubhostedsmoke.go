// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/json"
	"fmt"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v91/github"

	githubadapter "github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// Inputs and limits for the hosted runner verification.
const (
	// GitHubHostedSmokeCommitEnv pins the reviewed workflow revision for the live smoke test.
	GitHubHostedSmokeCommitEnv = "FORGE_CI_LIVE_HOSTED_SMOKE_COMMIT"
	GitHubHostedSmokeTargetEnv = "FORGE_CI_LIVE_HOSTED_SMOKE_TARGET"
	GitHubHostedSmokeRepoEnv   = "FORGE_CI_LIVE_HOSTED_SMOKE_REPO"
	GitHubHostedSmokeRepoIDEnv = "FORGE_CI_LIVE_HOSTED_SMOKE_REPO_ID"
	hostedSmokeWorkflow        = "forge-ci-hosted-smoke.yml"
	hostedSmokeJob             = "Forge CI hosted artifact round trip"
	hostedSmokeArtifactLimit   = 256 << 10
)

type hostedTarget struct {
	arch, kernel, label string
	cpu                 macho.Cpu
}

func nativeHostedTarget(target string) (hostedTarget, bool) {
	switch target {
	case "darwin/arm64":
		return hostedTarget{archARM64, "Darwin", "macos-15", macho.CpuArm64}, true
	case "darwin/amd64":
		return hostedTarget{"x86_64", "Darwin", "macos-15-intel", macho.CpuAmd64}, true
	case githubDefaultPlatforms:
		return hostedTarget{arch: "x86_64", kernel: "Linux", label: "ubuntu-latest"}, true
	default:
		return hostedTarget{}, false
	}
}

var (
	hostedSmokeMacVersion    = regexp.MustCompile(`^15\.[0-9]+(?:\.[0-9]+)?\n$`)
	hostedSmokeUbuntuVersion = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\n$`)
)

// RunGitHubHostedSmoke dispatches exactly one fixed conformance job, then
// verifies the archive from its first attempt without any Forgejo connection.
func (trial *GitHubTrial) RunGitHubHostedSmoke(name string, repoID int64, commit, target string) {
	tb := trial.tb
	tb.Helper()

	repository := trial.org + "/" + name

	dispatch := githubadapter.HostedSmokeRequest{Repository: repository, RepositoryID: repoID, Commit: commit, Target: target}
	if err := dispatch.Validate(); err != nil || commit == "" {
		tb.Fatalf("hosted smoke requires a lender name in the authorized organization, its repository ID, a full reviewed workflow commit and an approved target: %v", err)
	}

	platform, ok := nativeHostedTarget(target)
	if !ok {
		tb.Fatalf("%s must be darwin/arm64, darwin/amd64 or linux/amd64", GitHubHostedSmokeTargetEnv)
	}

	ctx, cancel := context.WithTimeout(Context(tb), 12*time.Minute)
	defer cancel()

	trial.requirePrivateSmokeLender(ctx, name, repoID)

	receipt, err := githubadapter.DispatchHostedSmoke(ctx, dispatch, runcontext.OperatorCredential(trial.token))
	if err != nil {
		tb.Fatalf("hosted smoke: %v", err)
	}

	id, request := receipt.RunID, receipt.RequestID
	tb.Logf("hosted smoke request=%s run=%d commit=%s", request, id, commit)

	if err := waitHostedSmokeRun(ctx, trial.api, trial.org, name, receipt); err != nil {
		tb.Fatalf("%v", err)
	}

	jobID := trial.hostedSmokeJobID(ctx, name, id, platform.label)
	artifact := trial.hostedSmokeArtifact(ctx, name, id, request)

	archive, err := readHostedSmokeArchive(ctx, trial.api, trial.org, name, artifact)
	if err != nil {
		tb.Fatalf("read hosted smoke artifact %d: %v", artifact.GetID(), err)
	}

	executableSHA, err := verifyHostedSmokeArchive(archive, id, commit, request, platform)
	if err != nil {
		tb.Fatalf("%v", err)
	}

	archiveSHA := fmt.Sprintf("%x", sha256.Sum256(archive))
	if "sha256:"+archiveSHA != artifact.GetDigest() {
		tb.Fatalf("hosted smoke artifact %d digest mismatch", artifact.GetID())
	}

	artifactID := artifact.GetID()
	if root := trial.evidenceRoot(); root != "" {
		dir := filepath.Join(root, fmt.Sprintf("hosted-smoke-%d-%d", id, artifactID))

		receipt, err := json.MarshalIndent(map[string]any{
			"repository": receipt.Repository, "repository_id": repoID, "workflow_id": receipt.WorkflowID,
			"workflow_commit": commit, "request_id": request, "target": target,
			"run_id": id, "attempt": 1, "job_id": jobID, "artifact_id": artifactID, "archive_bytes": len(archive),
			"archive_sha256": archiveSHA, "executable_sha256": executableSHA,
		}, "", "  ")
		if err != nil {
			tb.Fatalf("encode hosted smoke receipt: %v", err)
		}

		if err := writeSnapshotEvidence(dir, "artifact.zip", archive); err != nil {
			tb.Fatalf("retain verified hosted smoke archive: %v", err)
		}

		if err := writeSnapshotEvidence(dir, "receipt.json", append(receipt, '\n')); err != nil {
			tb.Fatalf("retain hosted smoke receipt: %v", err)
		}

		tb.Logf("hosted smoke evidence=%s", dir)
	}

	tb.Logf("hosted smoke commit=%s run=%d attempt=1 job=%d artifact=%d target=%s archive-sha256=%s executable-sha256=%s payload=verified",
		commit, id, jobID, artifactID, target, archiveSHA, executableSHA)
}

func readHostedSmokeArchive(ctx context.Context, api *github.Client, owner, name string, artifact *github.Artifact) ([]byte, error) {
	location, _, err := api.Actions.DownloadArtifact(ctx, owner, name, artifact.GetID(), 0)
	if err != nil || !allowedHostedSmokeBlob(location) {
		// SDK/transport errors can contain the private, presigned URL.
		return nil, fmt.Errorf("GitHub did not return an approved HTTPS artifact location: %w", errs.ErrValidation)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not prepare the artifact download: %w", errs.ErrValidation)
	}

	client := *hostedReads
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("artifact download failed: %w", errs.ErrDependencyUnavailable)
	}

	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("artifact download returned HTTP %d: %w", response.StatusCode, errs.ErrValidation)
	}

	archive, err := io.ReadAll(io.LimitReader(response.Body, hostedSmokeArtifactLimit+1))
	if err != nil || len(archive) > hostedSmokeArtifactLimit || int64(len(archive)) != artifact.GetSizeInBytes() {
		return nil, fmt.Errorf("artifact download did not match the bounded size in GitHub metadata: %w", errs.ErrValidation)
	}

	return archive, nil
}

func allowedHostedSmokeBlob(location *url.URL) bool {
	if location == nil || location.Scheme != httpsScheme || location.User != nil || location.Port() != "" || location.Opaque != "" {
		return false
	}

	host := strings.ToLower(location.Hostname())

	return strings.HasSuffix(host, ".blob.core.windows.net") || strings.HasSuffix(host, ".actions.githubusercontent.com")
}

func waitHostedSmokeRun(ctx context.Context, api *github.Client, owner, name string, receipt githubadapter.HostedSmokeReceipt) error {
	id := receipt.RunID

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		run, _, err := api.Actions.GetWorkflowRunByID(ctx, owner, name, id)
		if err != nil {
			return fmt.Errorf("read exact hosted smoke run %d: %w", id, err)
		}

		if run.GetID() != id || run.GetRunAttempt() > 1 {
			return fmt.Errorf("hosted smoke run %d returned a different run or a rerun: %w", id, errs.ErrValidation)
		}

		if run.GetStatus() == runCompleted {
			// GitHub can populate run metadata asynchronously after dispatch.
			// Require the full identity before using any job or artifact result.
			if !matchesHostedSmokeRun(run, receipt) {
				return fmt.Errorf("hosted smoke run %d does not match the reviewed first dispatch: %w", id, errs.ErrValidation)
			}

			if run.GetConclusion() != runSuccess {
				return fmt.Errorf("hosted smoke run %d concluded %s: %w", id, run.GetConclusion(), errs.ErrValidation)
			}

			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for hosted smoke run %d: %w", id, ctx.Err())
		case <-ticker.C:
		}
	}
}

func matchesHostedSmokeRun(run *github.WorkflowRun, receipt githubadapter.HostedSmokeReceipt) bool {
	return run.GetID() == receipt.RunID && run.GetRunAttempt() == 1 && run.GetEvent() == EventWorkflowDispatch && run.GetHeadSHA() == receipt.Commit &&
		run.GetWorkflowID() == receipt.WorkflowID && run.GetPath() == ".github/workflows/"+hostedSmokeWorkflow &&
		run.GetDisplayTitle() == "Forge CI hosted smoke "+receipt.RequestID && run.GetRepository().GetID() == receipt.RepositoryID
}

func matchesHostedSmokeJob(job *github.WorkflowJob, id int64, label string) bool {
	return job.GetID() > 0 && job.GetRunID() == id && job.GetRunAttempt() == 1 && job.GetName() == hostedSmokeJob &&
		job.GetStatus() == runCompleted && job.GetConclusion() == runSuccess && slices.Contains(job.Labels, label)
}

func verifyHostedSmokeArchive(archive []byte, id int64, commit, request string, platform hostedTarget) (string, error) {
	files, err := ZIPTree(archive, hostedSmokeArtifactLimit)
	if err != nil {
		return "", fmt.Errorf("decode hosted smoke artifact: %w", err)
	}

	if len(files) != 3 || string(files["payload.txt"]) != "forge-ci hosted artifact smoke\n" {
		return "", fmt.Errorf("hosted smoke artifact does not contain the exact expected payload and runner evidence: %w", errs.ErrValidation)
	}

	prefix := fmt.Sprintf("request=%s\nrun=%d\nattempt=1\ncommit=%s\nhosting=github-hosted\narch=%s\nkernel=%s\nversion=", request, id, commit, platform.arch, platform.kernel)

	version, ok := strings.CutPrefix(string(files["runner.txt"]), prefix)
	if !ok {
		return "", fmt.Errorf("hosted smoke runner evidence does not match the request, attempt or selected platform: %w", errs.ErrValidation)
	}

	if err := checkSmokeExecutable(files["smoke"], version, platform); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", sha256.Sum256(files["smoke"])), nil
}

func (trial *GitHubTrial) hostedSmokeJobID(ctx context.Context, name string, id int64, label string) int64 {
	tb := trial.tb
	tb.Helper()

	jobs, res, err := trial.api.Actions.ListWorkflowJobsAttempt(ctx, trial.org, name, id, 1, &github.ListOptions{PerPage: 2})
	if err != nil || res == nil || res.NextPage != 0 || jobs.GetTotalCount() != 1 || len(jobs.Jobs) != 1 || !matchesHostedSmokeJob(jobs.Jobs[0], id, label) {
		tb.Fatalf("hosted smoke run %d did not report one successful hosted build job: %v", id, err)
	}

	return jobs.Jobs[0].GetID()
}

func (trial *GitHubTrial) hostedSmokeArtifact(ctx context.Context, name string, id int64, request string) *github.Artifact {
	tb := trial.tb
	tb.Helper()

	artifacts, res, err := trial.api.Actions.ListWorkflowRunArtifacts(ctx, trial.org, name, id, &github.ListOptions{PerPage: 2})
	if err != nil || res == nil || res.NextPage != 0 || artifacts.GetTotalCount() != 1 || len(artifacts.Artifacts) != 1 {
		tb.Fatalf("hosted smoke run %d did not report exactly one artifact: %v", id, err)
	}

	artifact := artifacts.Artifacts[0]
	if !validSmokeArtifact(artifact, request) {
		tb.Fatalf("hosted smoke run %d artifact receipt is invalid", id)
	}

	return artifact
}

func checkSmokeExecutable(smoke []byte, version string, platform hostedTarget) error {
	if platform.kernel == "Linux" {
		binary, err := elf.NewFile(bytes.NewReader(smoke))
		if !hostedSmokeUbuntuVersion.MatchString(version) || err != nil || binary.Class != elf.ELFCLASS64 || binary.Machine != elf.EM_X86_64 ||
			(binary.Type != elf.ET_EXEC && binary.Type != elf.ET_DYN) || binary.Entry == 0 {
			return fmt.Errorf("hosted smoke artifact is not an Ubuntu amd64 executable: %w", errs.ErrValidation)
		}
	} else {
		binary, err := macho.NewFile(bytes.NewReader(smoke))
		if !hostedSmokeMacVersion.MatchString(version) || err != nil || binary.Cpu != platform.cpu || binary.Type != macho.TypeExec {
			return fmt.Errorf("hosted smoke artifact does not contain a Mach-O executable for the selected architecture: %w", errs.ErrValidation)
		}
	}

	return nil
}

func validSmokeArtifact(artifact *github.Artifact, request string) bool {
	return artifact != nil && artifact.GetID() > 0 && artifact.GetName() == "hosted-smoke-"+request && artifact.Expired != nil && !artifact.GetExpired() && artifact.GetSizeInBytes() > 0 && artifact.GetSizeInBytes() <= hostedSmokeArtifactLimit && domaincontainer.ValidDigest(artifact.GetDigest())
}

func (trial *GitHubTrial) requirePrivateSmokeLender(ctx context.Context, name string, repoID int64) {
	tb := trial.tb
	tb.Helper()

	repository := trial.org + "/" + name

	repo, _, err := trial.api.Repositories.Get(ctx, trial.org, name)
	if err != nil || repo.GetID() != repoID || !repo.GetPrivate() || !strings.EqualFold(repo.GetFullName(), repository) {
		tb.Fatalf("hosted smoke requires the exact private lender in the authorized organization; no dispatch: %v", err)
	}
}
