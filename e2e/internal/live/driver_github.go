// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/githubclient"
	"codefloe.com/itiquette/forge-lab-contract/githubcontext"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/google/go-github/v91/github"
	"golang.org/x/crypto/nacl/box"
)

// GitHubDriver drives a hosted GitHub session authorized by githubcontext.Context.
type GitHubDriver struct {
	doc    *githubcontext.Context
	client *githubclient.Client
}

// NewGitHubDriver verifies the hosted GitHub context and constructs a driver.
func NewGitHubDriver(ctx context.Context, doc *githubcontext.Context, expectedOrgID int64) (*GitHubDriver, error) {
	client, err := githubclient.New(ctx, doc, expectedOrgID)
	if err != nil {
		return nil, fmt.Errorf("authorize github client: %w", err)
	}

	return &GitHubDriver{doc: doc, client: client}, nil
}

// Name returns "github".
func (d *GitHubDriver) Name() string { return "github" }

// Owner returns the authorized GitHub organization login for this session.
func (d *GitHubDriver) Owner() string { return d.client.Organization().Login }

// Close releases underlying GitHub client resources.
func (d *GitHubDriver) Close() {
	if d.client != nil {
		d.client.Close()
	}
}

// Preflight verifies the authenticated GitHub organization identity.
func (d *GitHubDriver) Preflight(_ context.Context) error {
	if d.client.Organization().ID == 0 {
		return fmt.Errorf("github client has no verified organization identity: %w", ErrUnconfigured)
	}

	return nil
}

// CreateScratchRepo creates a scratch repository inside the authorized GitHub organization.
func (d *GitHubDriver) CreateScratchRepo(ctx context.Context, label string, opts RepoOpts) (Repo, error) {
	if opts.ObjectFormat != "" && opts.ObjectFormat != formatSHA1 {
		return Repo{}, ErrUnsupported
	}
	suffix, err := randomHex(4)
	if err != nil {
		return Repo{}, err
	}

	name := fmt.Sprintf("%s%s-%s", DefaultNamespace, label, suffix)

	// nosemgrep: trailofbits.go.invalid-usage-of-modified-variable.invalid-usage-of-modified-variable
	ghRepo, err := d.client.CreateRepository(ctx, name, opts.Private)
	if err != nil {
		// The contract returns an acknowledged handle on visibility
		// mismatch. A name alone never authorizes a compensating delete.
		if ghRepo != nil && ghRepo.GetID() > 0 && ghRepo.GetName() == name &&
			ghRepo.GetOwner().GetID() == d.client.Organization().ID {
			clean, cancel := lanetime.CleanupContext(ctx, 2*time.Minute)
			defer cancel()
			err = errors.Join(err, d.deleteGitHubScratch(clean, name, ghRepo.GetID()))
		}

		return Repo{}, fmt.Errorf("create github scratch repo %q: %w", name, err)
	}

	return Repo{
		Owner:    d.client.Organization().Login,
		Name:     ghRepo.GetName(),
		ID:       ghRepo.GetID(),
		CloneURL: ghRepo.GetCloneURL(),
	}, nil
}

// ConfigureAuth sets Actions secrets (NaCl sealed-box encrypted) and Actions
// variables on the GitHub scratch repository.
func (d *GitHubDriver) ConfigureAuth(ctx context.Context, repo Repo, secrets, vars map[string]string) error {
	if len(secrets) > 0 {
		if err := d.setSecrets(ctx, repo, secrets); err != nil {
			return err
		}
	}

	for name, val := range vars {
		if err := setGitHubVariable(ctx, d.client.API().Actions, repo, name, val); err != nil {
			return err
		}
	}

	return nil
}

func setGitHubVariable(ctx context.Context, actions *github.ActionsService, repo Repo, name, val string) error {
	create := github.ActionsCreateVariableRequest{Name: name, Value: val}
	if _, err := actions.CreateRepoVariable(ctx, repo.Owner, repo.Name, create); err == nil {
		return nil
	}
	update := github.ActionsUpdateVariableRequest{Name: &name, Value: &val}
	if _, err := actions.UpdateRepoVariable(ctx, repo.Owner, repo.Name, name, update); err != nil {
		return fmt.Errorf("update github variable %s: %w", name, err)
	}

	return nil
}

// PushTree pushes the fixture directory to GitHub and triggers a push, PR, or tag.
func (d *GitHubDriver) PushTree(ctx context.Context, repo Repo, dir string, trigger Trigger) (string, error) {
	return pushWithTrigger(ctx, repo, dir, trigger, d.git, func(ctx context.Context, pr pushedPR) error {
		title := "e2e pull request"
		_, _, err := d.client.API().PullRequests.Create(ctx, repo.Owner, repo.Name, github.CreatePullRequest{
			Title: &title,
			Head:  pr.head,
			Base:  pr.base,
		})

		return err
	})
}

const githubCompleted = "completed"

func (trigger Trigger) githubHead() string {
	switch trigger.Kind {
	case TriggerTag:
		return trigger.Tag
	case TriggerPR:
		return cmp.Or(trigger.Branch, "e2e-pr")
	default:
		return cmp.Or(trigger.BaseBranch, defaultBranch)
	}
}

func (trigger Trigger) matchesGitHubRun(run *github.WorkflowRun, repoID int64) bool {
	head := trigger.githubHead()

	return repoID > 0 && run.GetRepository().GetID() == repoID && head != "" && run.GetHeadBranch() == head &&
		run.GetHeadSHA() == trigger.HeadSHA && run.GetEvent() == trigger.actionsEvent() &&
		run.GetPath() == ".github/workflows/"+trigger.Workflow
}

func completedGitHubRun(runs []*github.WorkflowRun, repoID int64, trigger Trigger) (RunResult, error) {
	if len(runs) == 0 {
		return RunResult{}, nil
	}
	run := runs[0]
	if len(runs) != 1 || run.GetID() <= 0 || run.GetRunAttempt() != 1 || !trigger.matchesGitHubRun(run, repoID) {
		return RunResult{}, fmt.Errorf("unexpected GitHub run identity: %w", ErrVerification)
	}
	if run.GetStatus() != githubCompleted {
		return RunResult{}, nil
	}

	return RunResult{
		ID:         strconv.FormatInt(run.GetID(), 10),
		Status:     run.GetStatus(),
		Conclusion: run.GetConclusion(),
		WebURL:     run.GetHTMLURL(),
	}, nil
}

// WaitForRun polls GitHub Actions workflow runs for repo until completion.
func (d *GitHubDriver) WaitForRun(ctx context.Context, repo Repo, trigger Trigger) (RunResult, error) {
	if trigger.Workflow == "" || trigger.HeadSHA == "" {
		return RunResult{}, ErrMissingInput
	}
	timeout := trigger.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("github run on %s/%s: %w", repo.Owner, repo.Name, ErrTimeout))
	defer cancel()
	run, err := pollGitHubWorkflow(ctx, d.client.API().Actions, repo, trigger)
	if err == nil && !run.Succeeded() {
		id, _ := githubRunID(run)
		api := d.client.API()
		var checks *github.ChecksService
		if trigger.Kind == TriggerPR && d.approvedGitHubOwner(repo) {
			checks = api.Checks
		}
		run.Details, run.jobMarkers = failedGitHubSteps(ctx, api.Actions, checks, repo, id)
	}

	return run, err
}

func pollGitHubWorkflow(ctx context.Context, actions *github.ActionsService, repo Repo, trigger Trigger) (RunResult, error) {
	discovery := time.Now().Add(30 * time.Second)
	for {
		runs, resp, err := actions.ListWorkflowRunsByFileName(ctx, repo.Owner, repo.Name, trigger.Workflow, &github.ListWorkflowRunsOptions{HeadSHA: trigger.HeadSHA, Event: trigger.actionsEvent()})
		// The first push can return before Actions indexes the workflow file.
		// Once the file is visible, a later 404 is no longer a discovery race.
		if err == nil {
			if !completeGitHubRuns(runs, resp) {
				return RunResult{}, fmt.Errorf("incomplete GitHub workflow run inventory: %w", ErrVerification)
			}
			discovery = time.Time{}
			run, matchErr := completedGitHubRun(runs.WorkflowRuns, repo.ID, trigger)
			if matchErr != nil || run.ID != "" {
				return run, matchErr
			}
		} else if !workflowIndexPending(resp, discovery) {
			return RunResult{}, fmt.Errorf("list github workflow runs: %w", err)
		}

		select {
		case <-ctx.Done():
			return RunResult{}, context.Cause(ctx)
		case <-time.After(5 * time.Second):
		}
	}
}

func workflowIndexPending(resp *github.Response, deadline time.Time) bool {
	return githubNotFound(resp) && time.Now().Before(deadline)
}

func githubNotFound(resp *github.Response) bool {
	return resp != nil && resp.Response != nil && resp.StatusCode == http.StatusNotFound
}

func githubAbsent(resp *github.Response, err error) bool {
	return err != nil && githubNotFound(resp)
}

// VerifySARIF binds the pushed PR head to the merge commit scanned by Actions.
func (d *GitHubDriver) VerifySARIF(ctx context.Context, result RunResult) error {
	repo := result.Repo
	id, err := strconv.ParseInt(result.ID, 10, 64)
	if err != nil {
		return err
	}
	run, _, err := d.client.API().Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
	if err != nil {
		return err
	}
	if run.GetID() != id || run.GetRunAttempt() != 1 || run.GetHeadSHA() != result.HeadSHA ||
		len(run.PullRequests) != 1 || run.PullRequests[0].GetNumber() <= 0 {
		return fmt.Errorf("run %d is not bound to one original PR attempt: %w", id, ErrVerification)
	}
	number := run.PullRequests[0].GetNumber()
	pr, _, err := d.client.API().PullRequests.Get(ctx, repo.Owner, repo.Name, number)
	if err != nil {
		return err
	}
	if !matchesScannedPR(pr, run.PullRequests[0], result.HeadSHA) {
		return fmt.Errorf("PR %d changed or lacks a merge commit: %w", number, ErrVerification)
	}

	return waitForAnalysis(ctx, d.client.API().CodeScanning, repo, fmt.Sprintf("refs/pull/%d/merge", number), pr.GetMergeCommitSHA())
}

const githubOpen = "open"

func matchesScannedPR(pr, linked *github.PullRequest, head string) bool {
	return pr.GetNumber() == linked.GetNumber() && pr.GetState() == githubOpen && pr.GetHead().GetSHA() == head &&
		linked.GetHead().GetSHA() == head && pr.GetBase().GetSHA() == linked.GetBase().GetSHA() &&
		pr.GetBase().GetSHA() != "" && pr.GetMergeCommitSHA() != ""
}

func processedAnalysis(result *github.ScanningAnalysis, ref, commit string) bool {
	return result.GetSarifID() != "" && result.GetError() == "" && result.GetRef() == ref && result.GetCommitSHA() == commit
}

func waitForAnalysis(ctx context.Context, scanning *github.CodeScanningService, repo Repo, ref, commit string) error {
	for {
		results, _, err := scanning.ListAnalysesForRepo(ctx, repo.Owner, repo.Name, &github.AnalysesListOptions{Ref: &ref})
		if err != nil {
			return err
		}
		for _, result := range results {
			if processedAnalysis(result, ref, commit) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("no processed SARIF for %s at %s: %w", ref, commit, ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}

// FetchRelease fetches a GitHub release by tag.
func (d *GitHubDriver) FetchRelease(ctx context.Context, repo Repo, tag string) (Release, error) {
	rel, _, err := d.client.API().Repositories.GetReleaseByTag(ctx, repo.Owner, repo.Name, tag)
	if err != nil {
		return Release{}, fmt.Errorf("fetch github release %s: %w", tag, err)
	}

	assets := make([]ReleaseAsset, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		assets = append(assets, ReleaseAsset{
			Name:        a.GetName(),
			DownloadURL: a.GetBrowserDownloadURL(),
			Size:        int64(a.GetSize()),
		})
	}

	return Release{
		TagName: rel.GetTagName(),
		Name:    rel.GetName(),
		HTMLURL: rel.GetHTMLURL(),
		Assets:  assets,
	}, nil
}

// Cleanup deletes the ID-bound scratch repository on GitHub.
func (d *GitHubDriver) Cleanup(ctx context.Context, repo Repo) error {
	if repo.ID <= 0 || repo.Name == "" || repo.Owner != d.client.Organization().Login {
		return ErrVerification
	}

	return d.deleteGitHubScratch(ctx, repo.Name, repo.ID)
}

func (d *GitHubDriver) deleteGitHubScratch(ctx context.Context, name string, id int64) error {
	if err := d.client.DeleteRepository(ctx, name, id); err != nil {
		return err
	}
	// Observe even acknowledged deletes. Never replay a write or follow
	// a replacement repository under a previously owned name.
	for {
		current, resp, err := d.client.API().Repositories.GetByID(ctx, id)
		if githubAbsent(resp, err) {
			return nil
		}
		if err != nil || current.GetID() != id || current.GetName() != name ||
			current.GetOwner().GetID() != d.client.Organization().ID {
			return fmt.Errorf("cannot confirm deletion of repository %d: %w", id, ErrVerification)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("repository %d still visible: %w", id, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

func (d *GitHubDriver) checkGitHubTarget(ctx context.Context, repo Repo, ref string, private bool) error {
	current, _, err := d.client.API().Repositories.GetByID(ctx, repo.ID)
	if err != nil {
		return err
	}
	if !matchesGitHubRepo(current, repo, d.client.Organization().ID, private) || ref != "refs/heads/"+current.GetDefaultBranch() {
		return ErrVerification
	}

	return nil
}

const (
	githubTrialOrg   = "hanklankorg"
	githubTrialOrgID = 341275058
	githubAll        = "all"
	githubUploaded   = "uploaded"
)

func (d *GitHubDriver) approvedGitHubOwner(repo Repo) bool {
	org := d.client.Organization()

	return org.ID == githubTrialOrgID && org.Login == githubTrialOrg && repo.Owner == org.Login
}

func matchesGitHubRepo(current *github.Repository, repo Repo, ownerID int64, private bool) bool {
	return current.GetID() == repo.ID && current.GetFullName() == repo.Owner+"/"+repo.Name &&
		current.GetOwner().GetID() == ownerID && current.Private != nil && current.GetPrivate() == private
}

func githubSourceFileAt(file *github.RepositoryContent, path string) bool {
	return file.GetType() == "file" && file.GetPath() == path && file.GetSize() > 0
}

func completeGitHubJobs(jobs *github.Jobs, resp *github.Response) bool {
	return resp != nil && resp.NextPage == 0 && jobs != nil && jobs.TotalCount != nil && jobs.GetTotalCount() == len(jobs.Jobs)
}

func completeGitHubArtifacts(items *github.ArtifactList, resp *github.Response) bool {
	return resp != nil && resp.NextPage == 0 && items != nil && items.TotalCount != nil && items.GetTotalCount() == int64(len(items.Artifacts))
}

func (d *GitHubDriver) setSecrets(ctx context.Context, repo Repo, secrets map[string]string) error {
	pubKey, _, err := d.client.API().Actions.GetRepoPublicKey(ctx, repo.Owner, repo.Name)
	if err != nil {
		return fmt.Errorf("get github repo public key: %w", err)
	}

	rawKey, err := base64.StdEncoding.DecodeString(pubKey.GetKey())
	if err != nil || len(rawKey) != 32 {
		return fmt.Errorf("decode github repo public key: %w", ErrVerification)
	}

	var peerKey [32]byte
	copy(peerKey[:], rawKey)

	for name, val := range secrets {
		encrypted, sealErr := box.SealAnonymous(nil, []byte(val), &peerKey, rand.Reader)
		if sealErr != nil {
			return fmt.Errorf("encrypt github secret %s: %w", name, sealErr)
		}

		_, err = d.client.API().Actions.CreateOrUpdateRepoSecret(ctx, repo.Owner, repo.Name, name, github.SecretRequest{
			KeyID:          pubKey.GetKeyID(),
			EncryptedValue: base64.StdEncoding.EncodeToString(encrypted),
		})
		if err != nil {
			return fmt.Errorf("set github secret %s: %w", name, err)
		}
	}

	return nil
}

const githubNoColor = "NO_COLOR=1"

func (d *GitHubDriver) git(ctx context.Context, dir string, args ...string) error {
	header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+d.doc.Token))
	fullArgs := append([]string{"-C", dir, "--config-env=http.https://github.com/.extraHeader=FCI_GIT_HEADER", "-c", "credential.helper="}, args...)

	// #nosec G204 -- fixed Git commands, credentials scoped to GitHub and kept out of argv.
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = append(fixtureGitEnv(), "FCI_GIT_HEADER="+header)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("github git %s: %w", args[0], err)
	}

	return nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return hex.EncodeToString(buf), nil
}
