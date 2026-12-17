// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestRepository_ObjectFormatRoundTrip(t *testing.T) {
	_, drivers := openLabDrivers(t)
	binary := buildLabCLI(t)
	for _, d := range drivers {
		for _, visibility := range []string{"public", "private"} {
			for _, format := range []string{"sha1", "sha256"} {
				t.Run(liveCase(t, string(endpointOf(t, d).Name)+"/"+visibility+"/"+format), func(t *testing.T) {
					checkTaggedCheckout(t, d, binary, format, visibility == "private")
				})
			}
		}
	}
}

func formatRepo(t *testing.T, d live.ForgeDriver, format string, private bool) live.Repo {
	t.Helper()

	return live.NewScratchRepo(workContext(t), t, d, "format", live.RepoOpts{ObjectFormat: format, Private: private})
}

func TestGitLabCheck_ExclusiveBuilder(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, ordinary string) {
		t.Helper()
		ctx := workContext(t)
		tags := kanikoRoute(t, d)
		image := pinnedImage(t, "PROBE_IMAGE")
		repo := formatRepo(t, d, "sha1", true)
		builder, err := d.ProjectBuilder(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		workflow := fmt.Sprintf(`default:
  image: %s
variables:
  GIT_STRATEGY: empty
ordinary:
  tags: %s
  script:
    - test "$CI_RUNNER_ID" -ne %d
builder:
  tags: %s
  script:
    - test "$CI_RUNNER_ID" -eq %d
`, image, ordinary, builder, labelsJSON(tags), builder)
		run, err := d.CheckPipeline(ctx, repo, workflow)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("pipeline=%s head=%s expected builder=%d", run.WebURL, run.HeadSHA, builder)
		if !run.Succeeded() {
			t.Fatalf("routing probe: %s", run.Status)
		}
		control, err := d.VerifyBuilderRoute(ctx, run, builder)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("ordinary=%d tags=%s builder=%d tags=%v", control, ordinary, builder, tags)
	})
}

func TestGitLabCheck_ConsumerPipelineCommit(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, tags string) {
		t.Helper()
		layer := publishedLayerFor(t, suite.session, d)
		for _, tc := range []struct{ visibility, format string }{{"public", "sha1"}, {"private", "sha256"}} {
			t.Run(liveCase(t, tc.visibility+"-"+tc.format), func(t *testing.T) {
				repo := formatRepo(t, d, tc.format, tc.visibility == "private")
				workflow := fmt.Sprintf(`include:
  - component: %s/%s/check@%s
    inputs:
      forge-ci-repository: %s
      server-url: %s
      job-image: %s
      runner-tags: %s
      commands:
        - |
          set -eu
          test "$CI_PROJECT_VISIBILITY" = %s
          test -n "${CI_JOB_TOKEN:?}"
          test "$(git rev-parse --show-object-format)" = %s
          test "$(git rev-parse HEAD)" = "$CI_COMMIT_SHA"
          test "$(git rev-parse refs/heads/main)" = "$CI_COMMIT_SHA"
          test -f .gitlab-ci.yml
          test "$(git config --get remote.origin.url)" = "$CI_SERVER_URL/$CI_PROJECT_PATH.git"
          if git config --local --get-regexp '^http\..*extraheader$' >/dev/null; then exit 1; fi
          forge-ci --version
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.OwnerRepo, layer.WebBaseURL, goJobImage(t), tags, tc.visibility, tc.format)
				result, err := d.CheckPipeline(workContext(t), repo, workflow)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("consumer=%s/%s component=%s commit=%s pipeline=%s", repo.Owner, repo.Name, layer.SHA, result.HeadSHA, result.WebURL)
				if !result.Succeeded() || result.HeadSHA == layer.SHA {
					t.Fatalf("consumer checkout %s: %s", result.Status, result.WebURL)
				}
			})
		}
	})
}

func checkTaggedCheckout(t *testing.T, d live.ForgeDriver, binary, format string, private bool) {
	t.Helper()
	ctx := workContext(t)
	ep := endpointOf(t, d)
	repo := formatRepo(t, d, format, private)
	source := t.TempDir()
	git := fixtureGit(ctx, t, d, source)
	git("init", "--initial-branch=main", "--object-format="+format)
	const payload = "Object-format acceptance.\n"
	for _, file := range []string{"README.md", "later.txt"} {
		if err := os.WriteFile(filepath.Join(source, file), []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", "add "+file)
		if file == "README.md" {
			git("tag", "-a", "v1.0.0", "-m", "tagged")
		}
	}
	tag := git("rev-parse", "refs/tags/v1.0.0")
	commit := git("rev-parse", "v1.0.0^{commit}")
	head := git("rev-parse", "HEAD")
	git("push", repo.CloneURL, "main", "refs/tags/v1.0.0")
	dir := filepath.Join(t.TempDir(), "checkout")
	args := []string{"platform", "checkout", "--repository", repo.Owner + "/" + repo.Name, "--server-url", ep.WebBaseURL, "--ref", "v1.0.0", "--fetch-tags", "--workspace", dir}
	if private {
		args = append(args, "--token-file", "-")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = filepath.Dir(dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cmd.Dir, "FORGE_CI_PROVIDER=" + d.Name(), "SSL_CERT_FILE=" + suite.session.CAFile(), "GIT_SSL_CAINFO=" + suite.session.CAFile(), "GIT_TERMINAL_PROMPT=0"}
	if private {
		cmd.Stdin = strings.NewReader(ep.Credential.Token)
	} else if d.Name() == "gitlab" {
		// GitLab omits repository_object_format from anonymous metadata.
		// The historical probe authenticated the API, but not public Git.
		cmd.Env = append(cmd.Env, "GITLAB_TOKEN="+ep.Credential.Token, "CI_SERVER_URL="+ep.WebBaseURL)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v: %s", err, strings.ReplaceAll(string(out), ep.Credential.Token, "[redacted]"))
	}
	checkout := fixtureGit(ctx, t, d, dir)
	gotFormat := checkout("rev-parse", "--show-object-format")
	gotHead := checkout("rev-parse", "HEAD")
	gotTag := checkout("rev-parse", "refs/tags/v1.0.0")
	if gotFormat != format || gotHead != commit || commit == head || gotTag != tag {
		t.Fatalf("checkout format=%s HEAD=%s tag=%s; want %s %s %s (main=%s)", gotFormat, gotHead, gotTag, format, commit, tag, head)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "README.md")); err != nil || string(data) != payload {
		t.Fatalf("wrong checkout bytes: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "later.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected later file to be absent: %v", err)
	}
}
