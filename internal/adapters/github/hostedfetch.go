// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	sdk "github.com/google/go-github/v91/github"

	"github.com/diggsweden/forge-ci/internal/adapters/xcode"
	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

const (
	httpsScheme         = "https"
	gitCommitObjectType = "commit"
)

const hostedArchiveLimit = 256 << 10
const hostedProjectBinaryLimit = 128 << 20
const hostedProjectArchiveLimit = hostedProjectBinaryLimit + 1<<20

var (
	hostedNonce = regexp.MustCompile(`^[0-9a-f]{32}$`)

	errHostedRunPending = errors.New("run is not complete; fetch the same run again, do not redispatch")
)

// HostedArtifactReceipt binds a fetched artifact to the dispatched run and job.
type HostedArtifactReceipt struct {
	HostedSmokeReceipt

	Attempt       int    `json:"attempt"`
	JobID         int64  `json:"job_id"`
	ArtifactID    int64  `json:"artifact_id"`
	ArchiveSHA256 string `json:"archive_sha256"`
	BinarySHA256  string `json:"binary_sha256"`
	Bytes         int    `json:"archive_bytes"`
}

// FetchHostedSmoke reads one successful run. It cannot dispatch or rerun it.
func FetchHostedSmoke(ctx context.Context, receipt HostedSmokeReceipt, destination string, token runcontext.Credential, wait time.Duration) (HostedArtifactReceipt, error) {
	if receipt.PlanSHA256 != "" {
		return HostedArtifactReceipt{}, fmt.Errorf("a project receipt requires an authorized build plan: %w", errs.ErrUsage)
	}

	return fetchHosted(ctx, receipt, destination, token, wait, nil)
}

// FetchHostedProject stages the verified unsigned binary, not the ZIP. It is
// a snapshot handoff, not signed build provenance or publication authority.
func FetchHostedProject(ctx context.Context, receipt HostedSmokeReceipt, destination string, token runcontext.Credential, wait time.Duration, planBytes []byte, planSHA string) (HostedArtifactReceipt, error) {
	plan, err := build.VerifyHostedMacOSPlan(planBytes, planSHA)
	if err != nil {
		return HostedArtifactReceipt{}, err
	}

	if receipt.PlanSHA256 != planSHA || receipt.Target != plan.Request.Target || receipt.Tag == "" {
		return HostedArtifactReceipt{}, fmt.Errorf("project receipt does not match the authorized plan and protected tag: %w", errs.ErrValidation)
	}

	return fetchHosted(ctx, receipt, destination, token, wait, &plan)
}

func fetchHosted(ctx context.Context, receipt HostedSmokeReceipt, destination string, token runcontext.Credential, wait time.Duration, plan *build.HostedMacOSPlan) (HostedArtifactReceipt, error) {
	request := HostedSmokeRequest{Repository: receipt.Repository, RepositoryID: receipt.RepositoryID, Commit: receipt.Commit, Target: receipt.Target, Tag: receipt.Tag}
	if err := request.Validate(); err != nil {
		return HostedArtifactReceipt{}, err
	}

	if receipt.RunID <= 0 || receipt.WorkflowID <= 0 || !hostedNonce.MatchString(receipt.RequestID) || !hostedCommit.MatchString(receipt.Commit) || destination == "" {
		return HostedArtifactReceipt{}, fmt.Errorf("supply a completed dispatch receipt and a new output path: %w", errs.ErrUsage)
	}

	if wait < 0 || wait > 30*time.Minute {
		return HostedArtifactReceipt{}, fmt.Errorf("--wait must be between zero and 30m: %w", errs.ErrUsage)
	}

	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return HostedArtifactReceipt{}, fmt.Errorf("artifact destination must be a new file: %w", errs.ErrValidation)
	}

	api, blob, closeClient, err := hostedSmokeClient(token)
	if err != nil {
		return HostedArtifactReceipt{}, err
	}
	defer closeClient()

	if wait > 0 {
		call, cancel := context.WithTimeout(ctx, wait)
		defer cancel()

		ctx = call
	}

	result, archive, err := fetchHostedUntil(ctx, wait > 0, 5*time.Second, func(ctx context.Context) (HostedArtifactReceipt, []byte, error) {
		return readHostedResult(ctx, api, blob, receipt, plan)
	})
	if err != nil {
		return HostedArtifactReceipt{}, err
	}

	mode := os.FileMode(0600)
	if plan != nil {
		mode = 0700
	}

	if err := saveHostedArtifact(destination, archive, mode); err != nil {
		return HostedArtifactReceipt{}, fmt.Errorf("save verified result without overwriting destination: %w", err)
	}

	return result, nil
}

func fetchHostedUntil(ctx context.Context, wait bool, interval time.Duration, read func(context.Context) (HostedArtifactReceipt, []byte, error)) (HostedArtifactReceipt, []byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return HostedArtifactReceipt{}, nil, fmt.Errorf("waiting for exact run ended; do not redispatch: %w", err)
		}

		receipt, data, err := read(ctx)
		if !wait || !errors.Is(err, errHostedRunPending) {
			return receipt, data, err
		}

		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

func readHostedResult(ctx context.Context, api *sdk.Client, blob *http.Client, receipt HostedSmokeReceipt, plan *build.HostedMacOSPlan) (HostedArtifactReceipt, []byte, error) {
	path, title, artifactName, limit := hostedSmokePath, "Forge CI hosted smoke "+receipt.RequestID, "hosted-smoke-"+receipt.RequestID, hostedArchiveLimit
	if plan != nil {
		path, title, artifactName, limit = hostedProjectPath, "Forge CI project "+receipt.RequestID+" "+receipt.PlanSHA256, "hosted-project-"+receipt.RequestID, hostedProjectArchiveLimit
	}

	owner, repo, _ := strings.Cut(receipt.Repository, "/")

	if err := checkHostedRun(ctx, api, owner, repo, receipt, path, title); err != nil {
		return HostedArtifactReceipt{}, nil, err
	}

	jobID, err := checkedHostedJobID(ctx, api, owner, repo, receipt)
	if err != nil {
		return HostedArtifactReceipt{}, nil, err
	}

	artifact, err := checkedHostedArtifact(ctx, api, owner, repo, receipt.RunID, artifactName, int64(limit))
	if err != nil {
		return HostedArtifactReceipt{}, nil, err
	}

	location, _, err := api.Actions.DownloadArtifact(ctx, owner, repo, artifact.GetID(), 0)
	if err != nil || !hostedArtifactLocation(location) {
		return HostedArtifactReceipt{}, nil, fmt.Errorf("GitHub did not return an approved HTTPS artifact location: %w", errs.ErrValidation)
	}

	archive, err := readHostedArtifactBlob(ctx, blob, location, artifact, int64(limit))
	if err != nil {
		return HostedArtifactReceipt{}, nil, err
	}

	if plan != nil {
		binary, err := readHostedProjectBinary(archive)
		if err != nil {
			return HostedArtifactReceipt{}, nil, err
		}

		verified, err := xcode.VerifyHostedBinaryBytes(ctx, *plan, receipt.PlanSHA256, binary)
		if err != nil {
			return HostedArtifactReceipt{}, nil, err
		}

		return HostedArtifactReceipt{HostedSmokeReceipt: receipt, Attempt: 1, JobID: jobID, ArtifactID: artifact.GetID(),
			ArchiveSHA256: strings.TrimPrefix(artifact.GetDigest(), "sha256:"), BinarySHA256: verified.SHA256, Bytes: len(archive)}, binary, nil
	}

	binarySHA, err := verifyHostedEvidence(archive, receipt)
	if err != nil {
		return HostedArtifactReceipt{}, nil, err
	}

	return HostedArtifactReceipt{HostedSmokeReceipt: receipt, Attempt: 1, JobID: jobID, ArtifactID: artifact.GetID(),
		ArchiveSHA256: strings.TrimPrefix(artifact.GetDigest(), "sha256:"), BinarySHA256: binarySHA, Bytes: len(archive)}, archive, nil
}

func hostedJobMatches(job *sdk.WorkflowJob, receipt HostedSmokeReceipt) bool {
	profile, ok := hostedSmokeTargets[receipt.Target]

	name := "Forge CI hosted artifact round trip"
	if receipt.PlanSHA256 != "" {
		name = "Forge CI hosted project build"
	}

	return job != nil && job.GetID() > 0 && job.GetRunID() == receipt.RunID && job.GetRunAttempt() == 1 &&
		job.GetHeadSHA() == receipt.Commit && job.GetStatus() == "completed" &&
		job.GetConclusion() == "success" && job.GetName() == name && job.GetRunnerGroupName() == "GitHub Actions" &&
		ok && slices.Equal(job.Labels, []string{profile.label})
}

func hostedArtifactLocation(location *url.URL) bool {
	if location == nil || location.Scheme != httpsScheme || location.User != nil || location.Port() != "" || location.Opaque != "" || location.Fragment != "" {
		return false
	}

	host := strings.ToLower(location.Hostname())

	return strings.HasSuffix(host, ".blob.core.windows.net") || strings.HasSuffix(host, ".actions.githubusercontent.com")
}

func readHostedArtifactBlob(ctx context.Context, blob *http.Client, location *url.URL, artifact *sdk.Artifact, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not prepare artifact download: %w", errs.ErrValidation)
	}

	req.Header.Set("Accept-Encoding", "identity")

	client := *blob
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("artifact download failed: %w", errs.ErrDependencyUnavailable)
	}

	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("artifact download returned HTTP %d: %w", res.StatusCode, errs.ErrValidation)
	}

	if encoding := res.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return nil, fmt.Errorf("artifact storage returned an unexpected content encoding: %w", errs.ErrValidation)
	}

	archive, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(archive)) != artifact.GetSizeInBytes() || "sha256:"+fmt.Sprintf("%x", sha256.Sum256(archive)) != artifact.GetDigest() {
		return nil, fmt.Errorf("downloaded artifact did not match GitHub's declared size and SHA-256: %w", errs.ErrValidation)
	}

	return archive, nil
}

func readHostedProjectBinary(archive []byte) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) != 1 {
		return nil, fmt.Errorf("project artifact must contain exactly one file: binary: %w", errs.ErrValidation)
	}

	entry := z.File[0]
	if entry.Name != "binary" || !entry.Mode().IsRegular() || entry.UncompressedSize64 > hostedProjectBinaryLimit {
		return nil, fmt.Errorf("project artifact must contain one bounded regular file named binary: %w", errs.ErrValidation)
	}

	f, err := entry.Open()
	if err != nil {
		return nil, fmt.Errorf("could not open the project artifact binary: %w", errs.ErrValidation)
	}

	data, err := io.ReadAll(io.LimitReader(f, hostedProjectBinaryLimit+1))
	if errors.Join(err, f.Close()) != nil || len(data) > hostedProjectBinaryLimit || uint64(len(data)) != entry.UncompressedSize64 {
		return nil, fmt.Errorf("project artifact binary failed its size or integrity check: %w", errs.ErrValidation)
	}

	return data, nil
}

func saveHostedArtifact(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".forge-ci-hosted-artifact-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()

	if err := file.Chmod(mode); err != nil {
		_ = file.Close()

		return err
	}

	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}

	return os.Link(file.Name(), path)
}

func checkHostedRun(ctx context.Context, api *sdk.Client, owner, repo string, receipt HostedSmokeReceipt, path, title string) error {
	run, res, err := api.Actions.GetWorkflowRunByID(ctx, owner, repo, receipt.RunID)
	if err != nil {
		return hostedSmokeAPIError("read exact run", res, err)
	}

	if run.GetID() != receipt.RunID || run.GetRunAttempt() > 1 {
		return fmt.Errorf("GitHub returned a different run or a rerun: %w", errs.ErrValidation)
	}

	if run.GetStatus() != "completed" {
		return errHostedRunPending
	}

	if run.GetRunAttempt() != 1 || run.GetWorkflowID() != receipt.WorkflowID || run.GetRepository().GetID() != receipt.RepositoryID ||
		!strings.EqualFold(run.GetRepository().GetFullName(), receipt.Repository) || run.GetHeadSHA() != receipt.Commit || run.GetEvent() != "workflow_dispatch" ||
		run.GetPath() != path || run.GetDisplayTitle() != title || run.GetConclusion() != "success" {
		return fmt.Errorf("completed run is not the successful first attempt of the authorized workflow: %w", errs.ErrValidation)
	}

	return nil
}

func checkedHostedArtifact(ctx context.Context, api *sdk.Client, owner, repo string, runID int64, artifactName string, limit int64) (*sdk.Artifact, error) {
	artifacts, res, err := api.Actions.ListWorkflowRunArtifacts(ctx, owner, repo, runID, &sdk.ListOptions{PerPage: 2})
	if err != nil {
		return nil, hostedSmokeAPIError("read run artifacts", res, err)
	}

	if res == nil || res.NextPage != 0 || artifacts.GetTotalCount() != 1 || len(artifacts.Artifacts) != 1 {
		return nil, fmt.Errorf("run did not return exactly one artifact: %w", errs.ErrValidation)
	}

	artifact := artifacts.Artifacts[0]
	if artifact == nil || artifact.GetID() <= 0 || artifact.GetName() != artifactName || artifact.Expired == nil || artifact.GetExpired() ||
		artifact.GetSizeInBytes() <= 0 || artifact.GetSizeInBytes() > limit || !domaincontainer.ValidDigest(artifact.GetDigest()) {
		return nil, fmt.Errorf("run artifact lacks the required identity, digest, or bounded size: %w", errs.ErrValidation)
	}

	return artifact, nil
}

func checkedHostedJobID(ctx context.Context, api *sdk.Client, owner, repo string, receipt HostedSmokeReceipt) (int64, error) {
	jobs, res, err := api.Actions.ListWorkflowJobsAttempt(ctx, owner, repo, receipt.RunID, 1, &sdk.ListOptions{PerPage: 2})
	if err != nil {
		return 0, hostedSmokeAPIError("read run jobs", res, err)
	}

	if res == nil || res.NextPage != 0 || jobs.GetTotalCount() != 1 || len(jobs.Jobs) != 1 || !hostedJobMatches(jobs.Jobs[0], receipt) {
		return 0, fmt.Errorf("run did not return one successful job on the expected hosted target: %w", errs.ErrValidation)
	}

	return jobs.Jobs[0].GetID(), nil
}
