// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestConsumer_ReviewedReleaseRequest(t *testing.T) {
	forConsumerPR(t, func(t *testing.T, d live.ForgeDriver, spec live.Scenario) {
		t.Helper()
		signer, err := live.GenerateSSHSigner("")
		if err != nil {
			t.Fatal(err)
		}
		spec.Label = "review-request"
		spec.Trigger.Branch = "development"
		spec.Trigger.Overlays[".forge-ci/allowed_signers"] = signer.AllowedSigners
		spec.Trigger.Overlays[".forge-ci/artifacts.yml"] = snapshotDeclaration
		layer := publishedLayerFor(t, suite.session, d)
		if d.Name() == "forgejo" {
			// Introduce the caller in the reviewed change, not the initial push.
			spec.Trigger.HeadChanges[".forgejo/workflows/snapshot.yml"] = forgejoFilesWorkflow(t, layer, "main", "development")
			spec.Vars = map[string]string{"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags)}
		}
		run := runQualityGate(t, d, spec)
		if gl, ok := d.(*live.GitLabDriver); ok {
			body := gitlabFilesPolicy(t, gl, labelsJSON(layer.RunnerTags), "development")
			body = strings.Replace(body, `($CI_PIPELINE_SOURCE == "web" || $CI_PIPELINE_SOURCE == "api")`, `$CI_PIPELINE_SOURCE == "push"`, 1)
			t.Logf("merge snapshot policy=%s", pinSnapshotPolicy(workContext(t), t, gl, run.Repo, body))
		}
		spec.Trigger.HeadSHA = run.HeadSHA
		checkReviewedRequest(t, d, run, spec.Trigger, signer, buildLabCLI(t))
	})
}

type reviewDriver interface {
	MergeReviewed(ctx context.Context, repo live.Repo, pr live.Trigger) (string, error)
	PushRequest(ctx context.Context, dir, tag string, signer *live.SSHSigner) error
}

func checkReviewedRequest(t *testing.T, d live.ForgeDriver, review live.RunResult, pr live.Trigger, signer *live.SSHSigner, binary string) {
	t.Helper()
	ctx := workContext(t)
	repo := review.Repo
	dir, merge := mergeReviewed(t, d, repo, pr)
	checkMergeSnapshot(t, d, review, merge, pr)
	object := pushReviewedRequest(t, d, dir, signer)
	checkAuthorizedRequest(t, d, repo, pr, signer, binary, merge, object)
	if _, err := d.FetchRelease(ctx, repo, releaseTag); !errors.Is(err, live.ErrReleaseNotFound) {
		t.Fatalf("expected no publication from authorization alone: %v", err)
	}
}

func mergeReviewed(t *testing.T, d live.ForgeDriver, repo live.Repo, pr live.Trigger) (string, string) {
	t.Helper()
	ctx := workContext(t)
	driver, ok := d.(reviewDriver)
	if !ok {
		t.Fatal("missing native merge driver")
	}
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", pr.BaseBranch, repo.CloneURL, ".")
	base := git("rev-parse", "HEAD")
	source := "refs/remotes/origin/" + pr.Branch
	if git("rev-parse", source) != pr.HeadSHA || git("show", "-s", "--format=%P", source) != base {
		t.Fatal("reviewed change no longer based on main")
	}
	merge, err := driver.MergeReviewed(ctx, repo, pr)
	if err != nil {
		t.Fatal(err)
	}
	git("fetch", "--prune", "origin")
	git("merge", "--ff-only", "origin/"+pr.BaseBranch)
	if git("rev-parse", "HEAD") != merge || git("rev-parse", source) != pr.HeadSHA || git("show", "-s", "--format=%P", "HEAD") != base+" "+pr.HeadSHA || git("rev-parse", "HEAD^{tree}") != git("rev-parse", source+"^{tree}") {
		t.Fatalf("merge %s does not preserve reviewed history and tree", merge)
	}
	t.Logf("base=%s reviewed=%s merge=%s", base, pr.HeadSHA, merge)

	return dir, merge
}

func pushReviewedRequest(t *testing.T, d live.ForgeDriver, dir string, signer *live.SSHSigner) string {
	t.Helper()

	return pushVersionRequest(t, d, dir, signer, releaseTag)
}

func pushVersionRequest(t *testing.T, d live.ForgeDriver, dir string, signer *live.SSHSigner, version string) string {
	t.Helper()
	driver, ok := d.(reviewDriver)
	if !ok {
		t.Fatal("missing request driver")
	}
	ctx := workContext(t)
	git := fixtureGit(ctx, t, d, dir)
	git("config", "user.name", "forge-ci-e2e")
	git("config", "user.email", signer.Principal)
	request := "release-request/" + version
	if err := driver.PushRequest(ctx, dir, request, signer); err != nil {
		t.Fatal(err)
	}

	return git("rev-parse", "refs/tags/"+request)
}

func checkAuthorizedRequest(t *testing.T, d live.ForgeDriver, repo live.Repo, pr live.Trigger, signer *live.SSHSigner, binary, merge, object string) {
	t.Helper()
	ctx := workContext(t)
	source := "refs/remotes/origin/" + pr.Branch
	request := "release-request/" + releaseTag
	tag := "refs/tags/" + request
	// Verify from a clean reader. The checkout which signed the request
	// already has the tag, even if the forge never served that object.
	reader := t.TempDir()
	fresh := fixtureGit(ctx, t, d, reader)
	fresh("clone", "--branch", pr.BaseBranch, repo.CloneURL, ".")
	if fresh("rev-parse", "HEAD") != merge || fresh("rev-parse", source) != pr.HeadSHA ||
		fresh("rev-parse", tag) != object || fresh("rev-parse", tag+"^{commit}") != merge ||
		fresh("show", merge+":.forge-ci/allowed_signers") != strings.TrimSpace(signer.AllowedSigners) {
		t.Fatal("fresh clone did not recover the reviewed request and signer")
	}
	fresh("-c", "gpg.ssh.allowedSignersFile="+filepath.Join(reader, ".forge-ci", "allowed_signers"), "verify-tag", request)
	t.Logf("verified request object=%s signer=%s", object, signer.Fingerprint)
	verifyRequest(ctx, t, binary, reader, merge, pr.HeadSHA)
	checkRequestPrerequisites(ctx, t, d, repo, binary, reader)

	// Check the complete remote inventory after authorization. A lightweight
	// replacement would still resolve to the merge but lose the signature.
	want := []string{
		pr.HeadSHA + "\trefs/heads/" + pr.Branch,
		merge + "\trefs/heads/" + pr.BaseBranch,
		object + "\t" + tag,
	}
	got := strings.Split(fresh("ls-remote", "--refs", "origin", "refs/heads/*", "refs/tags/*"), "\n")
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatal("remote branches or signed request tag differ from reviewed history")
	}
}

// The merge push owns the run, but its source must be the exact reviewed
// development commit, even though the two commits have identical trees.
func checkMergeSnapshot(t *testing.T, d live.ForgeDriver, review live.RunResult, merge string, pr live.Trigger) {
	t.Helper()
	ctx := workContext(t)
	repo := review.Repo
	run, err := d.WaitForRun(ctx, repo, live.Trigger{
		Kind: live.TriggerPush, Workflow: "snapshot.yml", BaseBranch: pr.BaseBranch, HeadSHA: merge, Timeout: 25 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("merge snapshot run=%s %s", run.ID, run.WebURL)
	if !run.Succeeded() {
		t.Fatalf("merge snapshot: %s; %s", run.Status, run.FailureMarkers())
	}
	run.Repo, run.HeadSHA = repo, merge
	switch driver := d.(type) {
	case *live.GitLabDriver:
		out, fetchErr := driver.Snapshot(ctx, repo, run, pr.HeadSHA, "Snapshot: files cli")
		if fetchErr != nil {
			t.Fatal(fetchErr)
		}
		checkSnapshotFiles(t, out, "snapshot-files/cli/", pr.Branch, pr.HeadSHA)
	case *live.ForgejoDriver:
		if err := driver.VerifyMergeSnapshotRuns(ctx, review, run, pr.Branch); err != nil {
			t.Fatal(err)
		}
		bundle := "snapshot-images-files-cli-0.0.0-snapshot-" + pr.Branch + "-" + pr.HeadSHA[:7]
		ids, fetchErr := driver.RunArtifacts(ctx, run, "snapshot-images-plan", "snapshot-images", bundle)
		if fetchErr != nil {
			t.Fatal(fetchErr)
		}
		checkForgejoSnapshotFiles(t, driver, run, ids, bundle, pr.Branch, pr.HeadSHA)
	default:
		t.Fatal("missing snapshot driver")
	}
}

// Use the scratch owner's credential only in the local CLI. The PR jobs
// receive neither this token nor the request signer's private key.
func checkRequestPrerequisites(ctx context.Context, t *testing.T, d live.ForgeDriver, repo live.Repo, binary, dir string) {
	t.Helper()
	ep := endpointOf(t, d)
	token := ep.Credential.Token
	request := "release-request/" + releaseTag
	checks := filepath.Join(t.TempDir(), "checks.json")
	cmd := exec.CommandContext(ctx, binary, "validate", "prerequisites",
		"--repository", repo.Owner+"/"+repo.Name, "--server-url", ep.WebBaseURL,
		"--tag", request, "--ref-type", "tag", "--ref", "refs/tags/"+request,
		"--branch", "main", "--require-allowlisted-signer", "--checks-file", checks)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_TERMINAL_PROMPT=0",
		"SSL_CERT_FILE=" + suite.session.CAFile(), "FORGE_CI_PROVIDER=" + d.Name(), "RELEASE_TOKEN=" + token}
	if d.Name() == "gitlab" {
		cmd.Env = append(cmd.Env, "CI_SERVER_URL="+ep.WebBaseURL, "GITLAB_TOKEN="+token)
	} else {
		cmd.Env = append(cmd.Env, "FORGEJO_SERVER_URL="+ep.WebBaseURL, "FORGEJO_TOKEN="+token)
	}
	out, runErr := cmd.CombinedOutput()
	data, err := os.ReadFile(checks)
	if exposesToken(string(out), ep.Credential.Username, token) || exposesToken(string(data), ep.Credential.Username, token) {
		t.Fatal("prerequisites disclosed the scratch credential")
	}
	if runErr != nil || err != nil {
		t.Fatalf("prerequisites: %v; checks file: %v", runErr, err)
	}
	if !requestChecksPassed(data) {
		t.Fatal("expected successful signed request and bot checks without warnings")
	}
}

func requestChecksPassed(data []byte) bool {
	var report struct {
		Version int `json:"version"`
		Checks  []struct {
			Name   string `json:"name"`
			Result string `json:"result"`
		} `json:"checks"`
		Warnings []string `json:"warnings"`
	}
	// A bot unable to list branches still gets a successful check with a warning.
	if json.Unmarshal(data, &report) != nil || report.Version != 1 || len(report.Warnings) != 0 {
		return false
	}
	results := make(map[string]string)
	for _, check := range report.Checks {
		if _, duplicate := results[check.Name]; duplicate {
			return false
		}
		results[check.Name] = check.Result
	}
	for _, name := range []string{"tag-commit", "tag-signature", "release-token", "bot-permissions"} {
		if results[name] != "success" {
			return false
		}
	}

	return true
}

func TestOfflineRequestChecks(t *testing.T) {
	const good = `{"version":1,"checks":[{"name":"tag-commit","result":"success"},{"name":"tag-signature","result":"success"},{"name":"release-token","result":"success"},{"name":"bot-permissions","result":"success"}]}`
	if !requestChecksPassed([]byte(good)) {
		t.Fatal("rejected complete prerequisite report")
	}
	for _, bad := range []string{
		strings.Replace(good, `"version":1`, `"version":1,"warnings":["Bot token may have limited permissions"]`, 1),
		strings.Replace(good, `"bot-permissions"`, `"release-token"`, 1),
		strings.Replace(good, `"bot-permissions","result":"success"`, `"bot-permissions","result":"skipped"`, 1),
	} {
		if requestChecksPassed([]byte(bad)) {
			t.Fatalf("accepted insufficient evidence: %s", bad)
		}
	}
}

func verifyRequest(ctx context.Context, t *testing.T, binary, dir, merge, head string) {
	t.Helper()
	other, err := live.GenerateSSHSigner("")
	if err != nil {
		t.Fatal(err)
	}
	wrong := filepath.Join(t.TempDir(), "other")
	if err = os.WriteFile(wrong, []byte(other.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	const trusted = ".forge-ci/allowed_signers"
	for _, tc := range []struct {
		signers, expected, message string
		exit                       int
	}{
		{trusted, head, "not the authorised " + head, 1},
		{wrong, merge, "signature is valid but signer is not in allowed_signers", 77},
		{trusted, merge, "Release request signature verified: release-request/" + releaseTag + " -> " + releaseTag, 0},
	} {
		cmd := exec.CommandContext(ctx, binary, "validate", "release", "request", "--release-request", "release-request/"+releaseTag, "--tag", releaseTag, "--expected-commit", tc.expected, "--allowed-signers-file", tc.signers)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_SSL_CAINFO=" + suite.session.CAFile(), "GIT_TERMINAL_PROMPT=0"}
		out, runErr := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit || !strings.Contains(string(out), tc.message) {
			t.Fatalf("expected exit %d and %q, got %v: %s", tc.exit, tc.message, runErr, out)
		}
	}
}
