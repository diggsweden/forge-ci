// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// ExternalConsumer uses a private index. Neither the checkout's ignored files
// nor its history belong in the scratch project.
type ExternalConsumer struct {
	dir, source, format string
	Main, Head          string
	Workflow, Policy    string
	ReleaseMode         FileReleaseMode
	Checks              []string
	Packages            []string
	NPMDirectories      map[string]string
	report              consumerReport
}

const (
	consumerAuthor  = "forge-ci-e2e"
	consumerEmail   = "forge-ci-e2e@example.invalid"
	consumerSignOff = "Signed-off-by: " + consumerAuthor + " <" + consumerEmail + ">"
)

func consumerGit(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	// #nosec G204 -- only local Git plumbing and a trusted checkout path.
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(fixtureGitEnv(),
		"GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL=file", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_AUTHOR_NAME="+consumerAuthor, "GIT_COMMITTER_NAME="+consumerAuthor,
		"GIT_AUTHOR_EMAIL="+consumerEmail, "GIT_COMMITTER_EMAIL="+consumerEmail)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("consumer git %s: %v", args[0], err)
	}

	return strings.TrimSuffix(string(out), "\n")
}

func requireConsumerHEAD(t *testing.T, root, sha string) {
	t.Helper()
	if !filepath.IsAbs(root) || consumerGit(t, root, "", "rev-parse", "--show-prefix") != "" ||
		consumerGit(t, root, "", "rev-parse", "HEAD") != sha ||
		consumerGit(t, root, "", "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none") != "" {
		t.Fatal("expected an absolute, clean consumer checkout root at the trusted CONSUMER_SHA")
	}
}

// FreezeConsumer requires the operator's full reviewed commit, not a mutable
// branch. Clone without checkout so no filters or consumer scripts run here.
func FreezeConsumer(t *testing.T, root, sha string) ExternalConsumer {
	t.Helper()
	requireConsumerHEAD(t, root, sha)
	dir := t.TempDir()
	consumerGit(t, dir, "", "clone", "--no-local", "--no-checkout", "--no-tags", "--depth=1", "--", root, dir)
	format := consumerGit(t, dir, "", "rev-parse", "--show-object-format")
	if !matchesFormat(sha, format) || consumerGit(t, dir, "", "rev-parse", "HEAD") != sha {
		t.Fatal("consumer changed during staging")
	}
	requireConsumerHEAD(t, root, sha)

	return ExternalConsumer{dir: dir, source: sha, format: format}
}

// Stage rebuilds from the frozen tree for each endpoint, not the last trial's
// rendered files. The PR adds one marker, never a change to the gate.
func (c ExternalConsumer) Stage(t *testing.T, d ForgeDriver, layer PublishedLayer, workflow, image, lintImage string) ExternalConsumer {
	t.Helper()
	c.git(t, "read-tree", c.source)
	switch d.(type) {
	case *ForgejoDriver:
		c.Workflow = workflow
		c.bindActions(t, layer)
	case *GitLabDriver:
		c.bindComponents(t, layer, image, lintImage, false)
	default:
		t.Fatal(ErrUnsupported)
	}

	return c.stageMarker(t, layer)
}

// StageCommentSource uses the committed tree under an independent lint-only policy.
func (c ExternalConsumer) StageCommentSource(t *testing.T, layer PublishedLayer) ExternalConsumer {
	t.Helper()
	c.git(t, "read-tree", c.source)
	c.Workflow = "policy.yml"

	return c.stageMarker(t, layer)
}

// RepoOpts matches the scratch repository to the frozen object format.
func (c ExternalConsumer) RepoOpts(private bool) RepoOpts {
	return RepoOpts{Private: private, ObjectFormat: c.format}
}

// Trigger describes the staged consumer pull request.
func (c ExternalConsumer) Trigger() Trigger {
	return Trigger{Kind: TriggerPR, Workflow: c.Workflow, BaseBranch: defaultBranch, Branch: "consumer-trial",
		HeadSHA: c.Head, Timeout: 35 * time.Minute, externalConsumer: true}
}

// Branches returns the expected base and trial revisions.
func (c ExternalConsumer) Branches() map[string]string {
	return map[string]string{defaultBranch: c.Main, c.Trigger().Branch: c.Head}
}

func (c ExternalConsumer) git(t *testing.T, args ...string) string {
	t.Helper()

	return consumerGit(t, c.dir, "", args...)
}

func (c ExternalConsumer) put(t *testing.T, path, mode, body string) {
	t.Helper()
	blob := consumerGit(t, c.dir, body, "hash-object", "-w", "--stdin")
	c.git(t, "update-index", "--add", "--cacheinfo", mode, blob, path)
}

func (c ExternalConsumer) stageMarker(t *testing.T, layer PublishedLayer) ExternalConsumer {
	t.Helper()
	c.Main = c.git(t, "commit-tree", c.git(t, "write-tree"), "-m", "test: consumer snapshot "+c.source, "-m", consumerSignOff)
	c.Head = c.markerCommit(t)
	t.Logf("consumer %s (%s), workflow %s, main %s, head %s, layer %s@%s engine %s",
		c.source, c.format, c.Workflow, c.Main, c.Head, layer.OwnerRepo, layer.SHA, layer.EngineDigest)

	return c
}

func (c ExternalConsumer) markerCommit(t *testing.T) string {
	t.Helper()
	const marker = ".forge-ci-consumer-trial"
	if c.git(t, "ls-tree", c.source, "--", marker) != "" {
		t.Fatal("consumer already owns the trial marker")
	}
	// Split the tags so scanners don't attribute the marker's license to this Go file.
	const header = "# SPDX-FileCopyrightText" + ": 2026 Digg - Agency for Digital Government\n#\n" +
		"# SPDX-License-Identifier" + ": CC0-1.0\n\n"
	c.put(t, marker, "100644", header+c.source+"\n")

	return c.git(t, "commit-tree", c.git(t, "write-tree"), "-p", c.Main, "-m", "test: consumer pull request", "-m", consumerSignOff)
}

func (c ExternalConsumer) push(ctx context.Context, driver *labDriver, repo Repo) (pushedPR, error) {
	pr := pushedPR{base: defaultBranch, baseSHA: c.Main, head: c.Trigger().Branch, headSHA: c.Head}
	if repo.ObjectFormat != c.format || !matchesFormat(c.Head, c.format) || !matchesFormat(c.Main, c.format) {
		return pr, fmt.Errorf("consumer object format: %w", ErrVerification)
	}
	if _, err := driver.repositoryHandle(repo); err != nil {
		return pr, err
	}

	return pr, pr.pushConsumerRefs(ctx, driver.git, c.dir, repo.CloneURL, driver.endpoint.Forge)
}

func (pr pushedPR) pushConsumerRefs(ctx context.Context, git gitRunner, dir, remote string, forge labcontract.Forge) error {
	if err := git(ctx, dir, "push", "--no-follow-tags", remote, pr.baseSHA+":refs/heads/"+pr.base); err != nil {
		return err
	}

	return pr.pushConsumerHead(ctx, git, dir, remote, forge)
}

func (pr pushedPR) pushConsumerHead(ctx context.Context, git gitRunner, dir, remote string, forge labcontract.Forge) error {
	ref := pr.headSHA + ":refs/heads/" + pr.head
	if forge == labcontract.GitLab {
		// Branch visibility does not mean GitLab finished processing the push.
		// Let that push open the MR instead of racing it with a separate POST.
		return git(ctx, dir, "push", "--no-follow-tags", "-o", "merge_request.create", "-o", "merge_request.target="+pr.base,
			"-o", "merge_request.title=test: consumer trial", remote, ref)
	}

	return git(ctx, dir, "push", "--no-follow-tags", remote, ref)
}
