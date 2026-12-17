// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportTree_OnlyCommittedFixtureFilesReachScratch(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	ctx := t.Context()
	repo, _, err := initAndCommitTree(ctx, t.TempDir(), "main", "sha1", "", map[string]string{
		"fixture/src/bin/worker.rs": "fn main() {}",
		"fixture/.gitignore":        "/target/\n",
		"unrelated":                 "outside fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(repo) }()
	if err = applyOverlays(repo, map[string]string{
		"fixture/target/classes/App.class": "ignored",
		"fixture/producer/bin/App.class":   "untracked",
	}); err != nil {
		t.Fatal(err)
	}

	dir := ExportTree(ctx, t, repo, "HEAD:fixture")
	for _, path := range []string{"target", "producer", "unrelated"} {
		if _, err = os.Stat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected exported path %s: %v", path, err)
		}
	}
	scratch, _, err := initAndCommitTree(ctx, dir, "main", "sha1", "", map[string]string{"workflow.yml": "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	files, err := exec.CommandContext(ctx, "git", "-C", scratch, "ls-tree", "-r", "--name-only", "HEAD").Output()
	if err != nil || string(files) != ".gitignore\nsrc/bin/worker.rs\nworkflow.yml\n" {
		t.Fatalf("scratch files: %s (%v)", files, err)
	}
}

func TestPushWithTrigger(t *testing.T) {
	for format, width := range map[string]int{"sha1": 40, "sha256": 64} {
		t.Run(format, func(t *testing.T) { checkPushPR(t, format, width) })
	}
}

func checkPushPR(t *testing.T, format string, width int) {
	t.Helper()
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "Ambient User")
		t.Setenv("GIT_"+role+"_EMAIL", "ambient@example.invalid")
	}
	ctx := t.Context()
	fixture, remote := t.TempDir(), t.TempDir()
	if err := applyOverlays(fixture, map[string]string{"../escape": "bad"}); err == nil {
		t.Fatal("accepted escaping path")
	}
	if err := runLocalGit(ctx, remote, "init", "--bare", "--object-format="+format); err != nil {
		t.Fatal(err)
	}
	trigger := Trigger{Kind: TriggerPR, Branch: "feature", BaseBranch: "main", Overlays: map[string]string{".forgejo/workflows/pr.yml": "name: PR\n"}}
	trigger.HeadChanges = map[string]string{"finding_test.go": "package main\n"}
	var opened pushedPR
	sha, err := pushWithTrigger(ctx, Repo{CloneURL: remote, ObjectFormat: format}, fixture, trigger, runLocalGit, func(_ context.Context, pr pushedPR) error {
		opened = pr
		if pr.head != "feature" || pr.base != "main" {
			t.Fatalf("unexpected PR: %s to %s", pr.head, pr.base)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, "git", "-C", remote, "rev-parse", "feature", "main").Output()
	refs := strings.Fields(string(out))
	if err != nil || len(refs) != 2 || len(sha) != width || refs[0] != sha || refs[1] == sha || opened.headSHA != sha || opened.baseSHA != refs[1] {
		t.Fatalf("PR head %s, refs %s: %v", sha, out, err)
	}
	if err = runLocalGit(ctx, remote, "show", "feature:.forgejo/workflows/pr.yml"); err != nil {
		t.Fatal(err)
	}
	checkFixtureIdentity(t, remote, sha)
	if runLocalGit(ctx, remote, "show", "feature:finding_test.go") != nil || runLocalGit(ctx, remote, "show", "main:finding_test.go") == nil {
		t.Fatal("PR finding must only exist on the head")
	}
}

func checkFixtureIdentity(t *testing.T, remote, sha string) {
	t.Helper()
	const identity = "forge-ci-e2e <forge-ci-e2e@example.invalid>"
	const format = "--format=%an <%ae>|%cn <%ce>|%(trailers:key=Signed-off-by,valueonly,separator=%x2C)"
	out, err := exec.CommandContext(t.Context(), "git", "-C", remote, "log", "-2", format, sha).Output()
	// Head author, committer and sole sign-off, then base author and committer.
	pair := identity + "|" + identity + "|"
	want := pair + identity + "\n" + pair
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("unexpected fixture identities %q: %v", out, err)
	}
}

func TestRequestTagSignatures(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	ctx := t.Context()
	signer, err := GenerateSSHSigner("")
	if err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(t.TempDir(), "allowed_signers")
	if err := os.WriteFile(allowed, []byte(signer.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, signed := range []bool{false, true} {
		remote := t.TempDir()
		if err := runLocalGit(ctx, remote, "init", "--bare"); err != nil {
			t.Fatal(err)
		}
		trigger := Trigger{Kind: TriggerTag, Tag: "release-request/v0.1.0", Overlays: map[string]string{"source": "fixture"}}
		trigger.AdditionalTags = []string{"v0.0.1"}
		if signed {
			trigger.SigningKeyPEM = signer.PrivateKeyPEM
		}
		sha, err := pushWithTrigger(ctx, Repo{CloneURL: remote}, t.TempDir(), trigger, runLocalGit, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tag := range []string{"v0.0.1", trigger.Tag} {
			out, readErr := exec.CommandContext(ctx, "git", "-C", remote, "rev-parse", tag+"^{commit}").Output()
			if readErr != nil || strings.TrimSpace(string(out)) != sha {
				t.Fatalf("tag target %s, expected %s: %v", out, sha, readErr)
			}
		}
		err = runLocalGit(ctx, remote, "-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", trigger.Tag)
		if (err == nil) != signed {
			t.Fatalf("signed=%v: %v", signed, err)
		}
	}
}
