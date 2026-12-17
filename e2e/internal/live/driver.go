// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	defaultBranch         = "main"
	conclusionSuccess     = "success"
	conclusionFailure     = "failure"
	fieldValue            = "value"
	fieldName             = "name"
	fieldTitle            = "title"
	fieldEnvironmentScope = "environment_scope"
	releaseSigningScope   = "release-signing"
)

// Sentinel errors wrapped by live drivers and verifiers.
var (
	ErrReleaseNotFound = errors.New("release not found")
	ErrHTTPStatus      = errors.New("unexpected HTTP status")
	ErrMissingInput    = errors.New("missing required input")
	ErrUnsupported     = errors.New("unsupported operation")
	ErrTimeout         = errors.New("timed out waiting for forge run")
	ErrVerification    = errors.New("verification failed")
	ErrUnconfigured    = errors.New("not configured")
)

// TriggerKind selects how a scenario initiates a workflow/pipeline run.
type TriggerKind string

const (
	// TriggerPush pushes commits directly to a branch.
	TriggerPush TriggerKind = "push"
	// TriggerPR pushes a feature branch and opens a pull/merge request.
	TriggerPR TriggerKind = "pull_request"
	// TriggerTag pushes a Git tag (e.g. release-request/v1.0.0).
	TriggerTag TriggerKind = "tag"
)

// RepoOpts configures scratch repository creation.
type RepoOpts struct {
	Private      bool
	ObjectFormat string
}

// Repo is an acknowledged, ID-bound scratch repository handle.
type Repo struct {
	ObjectFormat       string
	PublicationProject string
	PublicationID      int64
	Owner              string
	Name               string
	ID                 int64
	CloneURL           string
	Handle             any   // provider-specific cleanup handle (e.g. *labclient.Repository)
	openedPR           *pull // scenario-local Forgejo creation receipt
}

// Trigger describes the event expected to launch a forge CI run.
type Trigger struct {
	Kind           TriggerKind
	Workflow       string // expected Forgejo workflow filename
	Branch         string
	BaseBranch     string
	Tag            string
	AdditionalTags []string // additional refs on the same release fixture commit
	SigningKeyPEM  string   // optional OpenSSH private key PEM for SSH-signed tags
	HeadSHA        string
	InitialMessage string            // Optional history input for changelog fixtures.
	Overlays       map[string]string // optional relative path -> content overlaid onto the fixture before commit
	HeadChanges    map[string]string // PR-only files; never present on the base
	Timeout        time.Duration

	externalConsumer bool // Use only scoped diagnostics for consumer-controlled jobs.
}

func (trigger Trigger) actionsEvent() string {
	if trigger.Kind == TriggerTag {
		return string(TriggerPush)
	}

	return string(trigger.Kind)
}

// RunResult captures the terminal outcome of a forge workflow/pipeline run.
type RunResult struct {
	Repo       Repo    // RunScenario keeps this repository alive until test cleanup.
	HeadSHA    string  // exact commit pushed by this scenario
	Release    Release // populated once when a scenario requires a published release
	ID         string
	Status     string
	Conclusion string // "success", "failure", "cancelled", etc.
	WebURL     string
	Details    string // optional failing job log excerpt for diagnostics
	jobMarkers string // allowlisted diagnostics grouped by provider job ID
}

// Succeeded reports whether the run finished with a passing conclusion.
func (r RunResult) Succeeded() bool {
	return r.Conclusion == conclusionSuccess
}

// ReleaseAsset is one downloadable file attached to a forge release.
type ReleaseAsset struct {
	Name        string
	DownloadURL string
	Size        int64
	private     *privateAssetRead
}

// Release captures a forge release and its attached assets. Native flags
// are nil on providers that do not expose them.
type Release struct {
	TagName           string
	Commit            string // Peeled release tag read independently from Git.
	Name              string
	HTMLURL           string
	Body              string
	Draft, Prerelease *bool
	Assets            []ReleaseAsset
}

// ForgeDriver is the single provider-neutral interface implemented for
// Forgejo, GitLab, and GitHub.
type ForgeDriver interface {
	Name() string
	Preflight(ctx context.Context) error
	CreateScratchRepo(ctx context.Context, label string, opts RepoOpts) (Repo, error)
	ConfigureAuth(ctx context.Context, repo Repo, secrets, vars map[string]string) error
	PushTree(ctx context.Context, repo Repo, dir string, trigger Trigger) (headSHA string, err error)
	WaitForRun(ctx context.Context, repo Repo, trigger Trigger) (RunResult, error)
	FetchRelease(ctx context.Context, repo Repo, tag string) (Release, error)
	Cleanup(ctx context.Context, repo Repo) error
}

// FixturePath resolves a file or directory in the harness's committed fixtures.
// Hosted trials point FORGE_CI_TEST_SOURCE at an older published layer checkout
// that does not contain e2e/fixtures, so fixtures always come from the harness
// checkout itself.
func FixturePath(ctx context.Context, t *testing.T, name string) string {
	t.Helper()
	fixture, file, _ := strings.Cut(name, "/")
	dir := ExportTree(ctx, t, "../../..", "HEAD:e2e/fixtures/"+fixture)

	return filepath.Join(dir, file)
}

// ExportTree materializes only the committed files of a fixture or layer.
// A private index keeps generated output and local edits out of scratch pushes.
func ExportTree(ctx context.Context, t *testing.T, repo, tree string) string {
	t.Helper()
	dir := t.TempDir()
	index := filepath.Join(t.TempDir(), "index")
	for _, args := range [][]string{{"read-tree", tree}, {"checkout-index", "-a", "--prefix=" + dir + "/"}} {
		// #nosec G204 -- fixed Git commands with a fixture tree or pinned layer SHA.
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		// checkout-index needs a work tree even with --prefix on a bare remote.
		cmd.Env = append(fixtureGitEnv(), "GIT_INDEX_FILE="+index, "GIT_WORK_TREE="+dir)
		if err := cmd.Run(); err != nil {
			t.Fatalf("export %s with git %s: %v", tree, args[0], err)
		}
	}

	return dir
}

// OfflinePRTrees stages a fixture through the same two pushes as a live PR.
// Return the trees received by a local bare remote, without any Git metadata.
func OfflinePRTrees(t *testing.T, spec Scenario) (string, string) {
	t.Helper()
	ctx, remote := t.Context(), t.TempDir()
	if spec.Trigger.Kind != TriggerPR {
		t.Fatal("expected a PR trigger")
	}
	if err := runLocalGit(ctx, remote, "init", "--bare", "--object-format=sha1"); err != nil {
		t.Fatal(err)
	}
	var pr pushedPR
	_, err := pushWithTrigger(ctx, Repo{CloneURL: remote}, spec.FixtureDir, spec.Trigger, runLocalGit, func(_ context.Context, pushed pushedPR) error {
		pr = pushed

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return ExportTree(ctx, t, remote, pr.baseSHA), ExportTree(ctx, t, remote, pr.headSHA)
}

// initAndCommitTree initializes a clean temporary Git repository from srcDir,
// applies any relative-path overlays, and creates one deterministic commit.
func initAndCommitTree(ctx context.Context, srcDir, branch, format, message string, overlays map[string]string) (string, string, error) {
	if branch == "" {
		branch = defaultBranch
	}

	tmp, err := os.MkdirTemp("", "forge-ci-e2e-tree-*")
	if err != nil {
		return "", "", fmt.Errorf("create temp git dir: %w", err)
	}

	if copyErr := os.CopyFS(tmp, os.DirFS(srcDir)); copyErr != nil {
		_ = os.RemoveAll(tmp)

		return "", "", fmt.Errorf("copy fixture %s: %w", srcDir, copyErr)
	}

	if ovErr := applyOverlays(tmp, overlays); ovErr != nil {
		_ = os.RemoveAll(tmp)

		return "", "", ovErr
	}

	gitSteps := [][]string{
		{"init", "-b", branch, "--object-format=" + format},
		{"config", "user.name", "forge-ci-e2e"},
		{"config", "user.email", "forge-ci-e2e@example.invalid"},
		{"add", "-A"},
		{"commit", "-m", cmp.Or(message, "chore: initial e2e fixture")},
	}
	for _, args := range gitSteps {
		if gitErr := runLocalGit(ctx, tmp, args...); gitErr != nil {
			_ = os.RemoveAll(tmp)

			return "", "", gitErr
		}
	}

	sha, err := resolveGitHEAD(ctx, tmp, format)
	if err != nil {
		_ = os.RemoveAll(tmp)

		return "", "", fmt.Errorf("rev-parse HEAD: %w", err)
	}

	return tmp, sha, nil
}

// fixtureGitEnv leaves author and committer selection to the scratch
// repository, independent of the operator's Git environment and configuration.
func fixtureGitEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
}

func runLocalGit(ctx context.Context, dir string, args ...string) error {
	// #nosec G204 -- git arguments are internal constants.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = fixtureGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, string(out))
	}

	return nil
}

type gitRunner func(ctx context.Context, dir string, args ...string) error

type pushedPR struct {
	head, base       string
	headSHA, baseSHA string
}

// pushWithTrigger initializes a repo from dir, pushes baseBranch, and executes
// the requested trigger event (push, tag, or PR/MR via openPR).
func pushWithTrigger(
	ctx context.Context,
	repo Repo, dir string,
	trigger Trigger,
	runGit gitRunner,
	openPR func(context.Context, pushedPR) error,
) (string, error) {
	baseBranch := cmp.Or(trigger.BaseBranch, defaultBranch)
	format := cmp.Or(repo.ObjectFormat, formatSHA1)
	tmp, headSHA, err := initAndCommitTree(ctx, dir, baseBranch, format, trigger.InitialMessage, trigger.Overlays)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err = runGit(ctx, tmp, "remote", "add", "origin", repo.CloneURL); err != nil {
		return "", err
	}

	if err = runGit(ctx, tmp, "push", "--force", "-u", "origin", baseBranch); err != nil {
		return "", err
	}

	switch trigger.Kind {
	case TriggerPush:
		return headSHA, nil
	case TriggerTag:
		return headSHA, pushFixtureTags(ctx, tmp, trigger, runGit)
	case TriggerPR:
		pr := pushedPR{head: cmp.Or(trigger.Branch, "e2e-pr"), base: baseBranch, baseSHA: headSHA}
		if err = pushPRTrigger(ctx, tmp, trigger.HeadChanges, pr.head, runGit); err != nil {
			return "", err
		}
		pr.headSHA, err = resolveGitHEAD(ctx, tmp, format)
		if err != nil {
			return "", err
		}

		return pr.headSHA, openPR(ctx, pr)
	default:
		return "", fmt.Errorf("trigger kind %q: %w", trigger.Kind, ErrUnsupported)
	}
}

func pushFixtureTags(ctx context.Context, dir string, trigger Trigger, runGit gitRunner) error {
	for _, tag := range trigger.AdditionalTags {
		if err := pushTagTrigger(ctx, dir, tag, trigger.SigningKeyPEM, runGit); err != nil {
			return err
		}
	}

	return pushTagTrigger(ctx, dir, trigger.Tag, trigger.SigningKeyPEM, runGit)
}

func pushTagTrigger(ctx context.Context, dir, tag, signingKeyPEM string, runGit gitRunner) error {
	if tag == "" {
		return fmt.Errorf("tag trigger requires Tag: %w", ErrMissingInput)
	}

	if signingKeyPEM == "" {
		if err := runGit(ctx, dir, "tag", "--no-sign", "-a", tag, "-m", "e2e trigger "+tag); err != nil {
			return err
		}

		return runGit(ctx, dir, "push", "origin", tag)
	}

	keyFile, err := os.CreateTemp("", "forge-ci-e2e-sshkey-*")
	if err != nil {
		return fmt.Errorf("create temp ssh signing key: %w", err)
	}
	defer func() { _ = os.Remove(keyFile.Name()) }()

	if writeErr := keyFile.Chmod(0o600); writeErr != nil {
		_ = keyFile.Close()

		return writeErr
	}

	if _, writeErr := keyFile.WriteString(signingKeyPEM); writeErr != nil {
		_ = keyFile.Close()

		return writeErr
	}

	if closeErr := keyFile.Close(); closeErr != nil {
		return closeErr
	}

	if err := runGit(ctx, dir, "-c", "gpg.format=ssh", "-c", "user.signingkey="+keyFile.Name(), "tag", "-s", "-a", tag, "-m", "e2e signed trigger "+tag); err != nil {
		return err
	}

	return runGit(ctx, dir, "push", "origin", tag)
}

func pushPRTrigger(ctx context.Context, dir string, changes map[string]string, branch string, runGit gitRunner) error {
	if err := runGit(ctx, dir, "checkout", "-b", branch); err != nil {
		return err
	}

	if err := applyOverlays(dir, changes); err != nil {
		return err
	}
	if err := runGit(ctx, dir, "add", "-A"); err != nil {
		return err
	}
	// All synthetic PR heads carry one sign-off from the fixture committer.
	if err := runLocalGit(ctx, dir, "commit", "--signoff", "--allow-empty", "-m", "chore: trigger PR validation"); err != nil {
		return err
	}

	return runGit(ctx, dir, "push", "origin", branch)
}
