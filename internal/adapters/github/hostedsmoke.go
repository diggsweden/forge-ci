// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	sdk "github.com/google/go-github/v91/github"

	hostedworkflow "github.com/diggsweden/forge-ci/examples/hosted-build/github-actions"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/repository"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

const hostedSmokePath = ".github/workflows/" + hostedworkflow.File
const hostedProjectFile = "forge-ci-hosted-project.yml"
const hostedProjectPath = ".github/workflows/" + hostedProjectFile

var (
	hostedCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hostedTag    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	githubLogin  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
)

// HostedSmokeRequest names the lender and workflow revision authorized for dispatch.
type HostedSmokeRequest struct {
	Repository, Commit, Target, Tag string
	RepositoryID                    int64
	CheckOnly                       bool
	PlanSHA256, WorkflowSHA256      string
}

// HostedSmokeReceipt records the checked workflow identity and dispatch result.
type HostedSmokeReceipt struct {
	Repository   string `json:"repository"`
	RepositoryID int64  `json:"repository_id"`
	Commit       string `json:"workflow_commit"`
	Target       string `json:"target"`
	RequestID    string `json:"request_id,omitempty"`
	RunID        int64  `json:"run_id,omitempty"`
	WorkflowID   int64  `json:"workflow_id,omitempty"`
	Tag          string `json:"workflow_tag,omitempty"`
	PlanSHA256   string `json:"plan_sha256,omitempty"`
}

// Validate checks the dispatch inputs before contacting the lender.
func (request HostedSmokeRequest) Validate() error {
	path, err := repository.ParseOwnerName(request.Repository)
	if err != nil || !validGitHubLogin(path.Namespace()) || len(path.Name()) > 100 || request.RepositoryID <= 0 {
		return fmt.Errorf("supply OWNER/REPO and its positive GitHub repository ID: %w", errs.ErrUsage)
	}

	if err := request.validateWorkflowRef(); err != nil {
		return err
	}

	if _, ok := hostedSmokeTargets[request.Target]; !ok {
		return fmt.Errorf("target must be darwin/arm64, darwin/amd64 or linux/amd64: %w", errs.ErrUsage)
	}

	if request.PlanSHA256 != "" || request.WorkflowSHA256 != "" {
		if !domaincontainer.ValidSHA256Hex(request.PlanSHA256) || !domaincontainer.ValidSHA256Hex(request.WorkflowSHA256) ||
			request.Tag == "" || request.Target == "linux/amd64" {
			return fmt.Errorf("project builds require both SHA-256 pins, a protected --tag and a macOS target: %w", errs.ErrUsage)
		}
	}

	return nil
}

func validGitHubLogin(owner string) bool {
	return githubLogin.MatchString(owner) && !strings.Contains(owner, "--")
}

// DispatchHostedSmoke checks the exact bundled workflow in an operator-owned
// lender. There is no arbitrary workflow, command or source input.
func DispatchHostedSmoke(ctx context.Context, request HostedSmokeRequest, token runcontext.Credential) (HostedSmokeReceipt, error) {
	if err := request.Validate(); err != nil {
		return HostedSmokeReceipt{}, err
	}

	api, _, closeClient, err := hostedSmokeClient(token)
	if err != nil {
		return HostedSmokeReceipt{}, err
	}
	defer closeClient()

	return dispatchHostedSmoke(ctx, api, request)
}

func hostedSmokeClient(token runcontext.Credential) (*sdk.Client, *http.Client, func(), error) {
	secret := token.For(defaultAPIBase)
	if secret == "" {
		return nil, nil, nil, fmt.Errorf("an explicit GitHub credential is required: %w", errs.ErrUsage)
	}

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, nil, nil, fmt.Errorf("default HTTPS transport is unavailable: %w", errs.ErrPrerequisite)
	}

	base := transport.Clone()
	base.Proxy = nil
	client := &http.Client{Transport: base, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	api, err := sdk.NewClient(sdk.WithHTTPClient(client), sdk.WithAuthToken(secret), sdk.WithMaxSecondaryRateLimitRetryAfterDuration(0))
	if err != nil {
		base.CloseIdleConnections()

		return nil, nil, nil, fmt.Errorf("configure GitHub client: %w", errs.ErrValidation)
	}

	return api, client, base.CloseIdleConnections, nil
}

func dispatchHostedSmoke(ctx context.Context, api *sdk.Client, request HostedSmokeRequest) (HostedSmokeReceipt, error) {
	owner, name, _ := strings.Cut(request.Repository, "/")

	repo, res, err := api.Repositories.Get(ctx, owner, name)
	if err != nil {
		return HostedSmokeReceipt{}, hostedSmokeAPIError("read lender repository", res, err)
	}

	project := request.PlanSHA256 != ""
	if !request.matchesLender(repo) {
		return HostedSmokeReceipt{}, fmt.Errorf("lender repository identity or state does not match: %w", errs.ErrValidation)
	}

	ref, commit, err := resolveHostedSmokeRef(ctx, api, request, owner, name, repo.GetDefaultBranch())
	if err != nil {
		return HostedSmokeReceipt{}, err
	}

	path, filename := hostedSmokePath, hostedworkflow.File
	if project {
		path, filename = hostedProjectPath, hostedProjectFile
	}

	if err := checkHostedWorkflow(ctx, api, owner, name, path, commit, request.WorkflowSHA256); err != nil {
		return HostedSmokeReceipt{}, err
	}

	workflow, res, err := api.Actions.GetWorkflowByFileName(ctx, owner, name, filename)
	if err != nil {
		return HostedSmokeReceipt{}, hostedSmokeAPIError("read registered lender workflow", res, err)
	}

	if workflow.GetID() <= 0 || workflow.GetPath() != path || workflow.GetState() != "active" {
		return HostedSmokeReceipt{}, fmt.Errorf("lender workflow is not active: %w", errs.ErrValidation)
	}

	receipt := HostedSmokeReceipt{Repository: repo.GetFullName(), RepositoryID: request.RepositoryID, Commit: commit, Target: request.Target, Tag: request.Tag, PlanSHA256: request.PlanSHA256}
	if request.CheckOnly {
		return receipt, nil
	}

	return dispatchVerifiedWorkflow(ctx, api, owner, name, workflow.GetID(), ref, receipt)
}

func resolveHostedSmokeRef(ctx context.Context, api *sdk.Client, request HostedSmokeRequest, owner, name, branchName string) (string, string, error) {
	if request.Tag == "" {
		branch, res, err := api.Repositories.GetBranch(ctx, owner, name, branchName, 0)
		if err != nil {
			return "", "", hostedSmokeAPIError("read lender default branch", res, err)
		}

		commit := branch.GetCommit().GetSHA()
		if !hostedCommit.MatchString(commit) {
			return "", "", fmt.Errorf("GitHub did not report an exact lender default-branch commit: %w", errs.ErrValidation)
		}

		if request.Commit != "" && commit != request.Commit {
			return "", "", fmt.Errorf("lender default branch is not the reviewed commit: %w", errs.ErrValidation)
		}

		return branchName, commit, nil
	}

	ref, res, err := api.Git.GetRef(ctx, owner, name, "tags/"+request.Tag)
	if err != nil {
		return "", "", hostedSmokeAPIError("read exact lender tag", res, err)
	}

	if ref.GetRef() != "refs/tags/"+request.Tag || ref.GetObject().GetType() != gitCommitObjectType || ref.GetObject().GetSHA() != request.Commit {
		return "", "", fmt.Errorf("lender tag must be a lightweight tag at the reviewed commit: %w", errs.ErrValidation)
	}
	// GitHub's dispatch API takes a branch or tag name. Fail closed if that
	// name is ambiguous or if GitHub cannot establish the branch is absent.
	_, res, err = api.Git.GetRef(ctx, owner, name, "heads/"+request.Tag)
	if err == nil {
		return "", "", fmt.Errorf("lender tag also names a branch; choose a distinct tag name: %w", errs.ErrValidation)
	}

	if res == nil || res.StatusCode != http.StatusNotFound {
		return "", "", hostedSmokeAPIError("check lender tag has no matching branch", res, err)
	}

	return request.Tag, request.Commit, nil
}

func hostedSmokeAPIError(operation string, res *sdk.Response, err error) error {
	if res != nil {
		return fmt.Errorf("%s: GitHub HTTP %d: %w", operation, res.StatusCode, errs.ErrValidation)
	}

	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", operation, err)
	}

	return fmt.Errorf("%s: no usable GitHub response: %w", operation, errs.ErrValidation)
}

func (request HostedSmokeRequest) validateWorkflowRef() error {
	if request.Commit != "" && !hostedCommit.MatchString(request.Commit) {
		return fmt.Errorf("--commit must be a full GitHub commit SHA: %w", errs.ErrUsage)
	}

	if request.Tag != "" && (request.Commit == "" || !hostedTag.MatchString(request.Tag) ||
		strings.Contains(request.Tag, "..") || strings.HasSuffix(request.Tag, ".lock") || strings.HasSuffix(request.Tag, ".")) {
		return fmt.Errorf("--tag requires a simple tag name and --commit with its full GitHub commit SHA: %w", errs.ErrUsage)
	}

	return nil
}

func checkHostedWorkflow(ctx context.Context, api *sdk.Client, owner, name, path, commit, digest string) error {
	project := digest != ""

	file, _, res, err := api.Repositories.GetContents(ctx, owner, name, path, &sdk.RepositoryContentGetOptions{Ref: commit})
	if err != nil {
		return hostedSmokeAPIError("read lender workflow; install it with hosted init", res, err)
	}

	if file.GetType() != "file" || file.GetPath() != path || file.GetSize() <= 0 || file.GetSize() > 64<<10 {
		return fmt.Errorf("lender workflow is not a bounded regular file at the expected path: %w", errs.ErrValidation)
	}

	body, err := file.GetContent()
	if err != nil || len(body) != file.GetSize() || (!project && body != hostedworkflow.Smoke()) ||
		(project && fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != digest) {
		return fmt.Errorf("lender workflow does not match the reviewed bytes: %w", errs.ErrValidation)
	}

	return nil
}

func dispatchVerifiedWorkflow(ctx context.Context, api *sdk.Client, owner, name string, workflowID int64, ref string, receipt HostedSmokeReceipt) (HostedSmokeReceipt, error) {
	var unique [16]byte
	if _, err := rand.Read(unique[:]); err != nil {
		return HostedSmokeReceipt{}, fmt.Errorf("generate hosted request ID: %w", err)
	}

	receipt.RequestID = hex.EncodeToString(unique[:])

	inputs := map[string]any{"request-id": receipt.RequestID, "target": receipt.Target, "expected-commit": receipt.Commit}
	if receipt.PlanSHA256 != "" {
		inputs["plan-sha256"] = receipt.PlanSHA256
	}

	details, res, err := api.Actions.CreateWorkflowDispatchEventByID(ctx, owner, name, workflowID, sdk.CreateWorkflowDispatchEventRequest{
		Ref: ref, ReturnRunDetails: new(true),
		Inputs: inputs,
	})
	if err != nil || details.GetWorkflowRunID() <= 0 {
		return HostedSmokeReceipt{}, fmt.Errorf("request %s has no exact run receipt; reconcile before retrying: %w", receipt.RequestID, hostedSmokeAPIError("dispatch fixed workflow", res, err))
	}

	receipt.RunID = details.GetWorkflowRunID()
	receipt.WorkflowID = workflowID

	return receipt, nil
}

func (request HostedSmokeRequest) matchesLender(repo *sdk.Repository) bool {
	return repo.GetID() == request.RepositoryID && strings.EqualFold(repo.GetFullName(), request.Repository) && !repo.GetFork() && !repo.GetArchived() && repo.GetDefaultBranch() != "" && (request.PlanSHA256 == "" || repo.GetPrivate())
}
