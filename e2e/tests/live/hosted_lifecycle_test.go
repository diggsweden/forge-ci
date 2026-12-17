// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
	"gopkg.in/yaml.v3"
)

const (
	hostedDevelopment = "development"
	hostedRequest     = "release-request/" + releaseTag
	reviewedGreeting  = "hello from reviewed development"
)

func TestGitHub_ConsumerLifecycle(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		d := openGitHubDriver(t)
		for _, visibility := range []string{"public", "private"} {
			t.Run(liveCase(t, visibility), func(t *testing.T) {
				hostedLifecycle(t, d, hostedConsumer{private: visibility == "private"})
			})
		}
		t.Run(liveCase(t, "meta-draft"), func(t *testing.T) {
			hostedLifecycle(t, d, hostedConsumer{metaDraft: true})
		})
		t.Run(liveCase(t, "meta-history"), func(t *testing.T) {
			hostedLifecycle(t, d, hostedConsumer{metaHistory: true})
		})
	})
}

type hostedConsumer struct {
	private, maven, scans, metaDraft, metaHistory bool
}

func (consumer hostedConsumer) meta() bool { return consumer.metaDraft || consumer.metaHistory }

func hostedLifecycle(t *testing.T, d *live.GitHubDriver, consumer hostedConsumer) {
	t.Helper()
	private := consumer.private
	ctx := workContext(t)
	provision := requiredEnv(t, "PROVISION_RELEASE")
	if !filepath.IsAbs(provision) {
		t.Fatal("expected an absolute path to the trusted GitHub release provisioner")
	}
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	bot := provisionedReleaseSigner(t)
	key := requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")
	files := consumer.files(t, requester.AllowedSigners+bot.AllowedSigners, readFixtureBytes(t, key))
	change := map[string]string{}
	var pkg *live.ScratchPackage
	spec := live.Scenario{
		Label: "gh-lifecycle", RepoOpts: live.RepoOpts{Private: private}, FixtureDir: t.TempDir(),
		Trigger: live.Trigger{Kind: live.TriggerPR, Workflow: "pullrequest.yml", Branch: hostedDevelopment,
			BaseBranch: "main", Overlays: files, HeadChanges: change, Timeout: 20 * time.Minute},
	}
	if consumer.maven {
		spec.Label = "maven"
		spec.BeforePush = func(ctx context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
			t.Helper()
			pkg = d.GuardMavenPackage(ctx, t, *repo, requiredEnv(t, "GHCR_CONTROLLER_FILE"), requiredEnv(t, "GHCR_PULL_TOKEN_FILE"), private)
		}
		mavenConsumerSources(t, files, change)
	} else {
		goConsumerSources(t, files, change)
	}
	var review live.RunResult
	if consumer.metaHistory {
		scratch := live.NewScratchRepo(ctx, t, d, spec.Label, spec.RepoOpts)
		head, pushErr := d.PushGitHubMetaReview(ctx, scratch, spec.FixtureDir, spec.Trigger)
		if pushErr != nil {
			t.Fatal(pushErr)
		}
		review = lifecycleRun(t, d, scratch, head, spec.Trigger)
	} else {
		review = live.RunScenario(ctx, t, d, spec)
	}
	repo := review.Repo
	hostedInventory(t, d, review)
	jobs, err := d.SelfBuildJobs(ctx, review)
	if err != nil {
		t.Fatal(err)
	}
	if !validPRJobs(jobs, nil) {
		t.Fatalf("run %s: expected exactly the four successful quality jobs, got %v", review.ID, jobs)
	}
	merge, err := d.MergeGitHubReview(ctx, review, private, hostedDevelopment)
	if err != nil {
		t.Fatalf("merge reviewed head: %v", err)
	}
	t.Logf("merged %s into main: %s", review.HeadSHA, merge)
	snapshot, dir := consumer.snapshot(t, d, review, merge, files, change, pkg)
	git := hostedHistoryGit(t, dir)
	// First point at which the trusted external provisioner may grant release
	// authority. The requester signs locally and is never the release writer.
	if err := d.ProvisionGitHubRequest(ctx, repo, private, dir, merge, provision, hostedRequest, requester); err != nil {
		t.Fatalf("request signed release: %v", err)
	}
	request := git("rev-parse", "refs/tags/"+hostedRequest)
	release := lifecycleRun(t, d, repo, merge, live.Trigger{Kind: live.TriggerTag, Tag: hostedRequest, Workflow: "release-workflow.yml"})
	checkHostedBootstrap(t, d, release)
	published := hostedInventory(t, d, review, snapshot, release)
	final := consumer.checkHistory(t, d, review, merge, request, requester, bot)
	if consumer.meta() {
		notes := hostedArchiveMember(t, consumer.archive(t, d, release, "release-changelog"), "ReleasenotesTmp", 1<<20)
		if !consumer.matchesMetaRelease(published, string(notes)) {
			t.Fatalf("expected fileless release (draft=%t) matching the release run's changelog", consumer.metaDraft)
		}
		t.Logf("review=%s snapshot=%s release=%s main=%s publication=%d", review.ID, snapshot.ID, release.ID, final, published.GetID())

		return
	}
	if published.GetDraft() || published.GetPrerelease() || published.PublishedAt == nil {
		t.Fatal("expected a published stable release")
	}
	assets := consumer.releaseFiles(t, d, repo, published, final, key)
	if consumer.maven {
		consumer.checkMavenDelivery(t, d, pkg, release, final, key, assets)
		if consumer.scans {
			checkHostedContainerScans(t, d, release)
		}
	}
	t.Logf("review=%s snapshot=%s release=%s request=%s final=%s assets=%d", review.ID, snapshot.ID, release.ID, request, final, len(published.Assets))
}

func (consumer hostedConsumer) checkHistory(t *testing.T, d *live.GitHubDriver, review live.RunResult, merge, request string, requester, bot *live.SSHSigner) string {
	t.Helper()
	ctx, repo := workContext(t), review.Repo
	mirror := t.TempDir()
	if err := d.GitHubHistory(ctx, repo, consumer.private, mirror); err != nil {
		t.Fatal(err)
	}
	git := hostedHistoryGit(t, mirror)
	final := git("rev-parse", "refs/heads/main")
	tag := "refs/tags/" + hostedRequest
	if git("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/development\nrefs/heads/main" ||
		git("rev-parse", "refs/heads/development") != review.HeadSHA || git("rev-parse", tag) != request ||
		git("rev-parse", tag+"^{commit}") != merge ||
		git("rev-parse", "refs/tags/"+releaseTag+"^{commit}") != final {
		t.Fatal("release must tag main and preserve the signed request and development")
	}
	allowed := filepath.Join(t.TempDir(), "request-signers")
	if err := os.WriteFile(allowed, []byte(requester.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", tag)
	if consumer.meta() {
		if final != merge {
			t.Fatal("a tag-only release must not advance main")
		}
		if err := os.WriteFile(allowed, []byte(bot.AllowedSigners), 0o600); err != nil {
			t.Fatal(err)
		}
		git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", "refs/tags/"+releaseTag)
	} else {
		if git("show", "-s", "--format=%P", final) != merge {
			t.Fatal("release must advance merged main by exactly one commit")
		}
		checkReleaseSigner(ctx, t, mirror, final, "refs/tags/"+releaseTag, bot)
	}

	return final
}

func goConsumerSources(t *testing.T, files, change map[string]string) {
	t.Helper()
	// Copy only the three known source files. A stray workflow in the fixture
	// directory must never become a caller with access to release credentials.
	for _, name := range []string{"go.mod", "main.go", "main_test.go"} {
		files[name] = string(readFixtureBytes(t, filepath.Join(fixturePath(t, "go-cli"), name)))
		if name != "go.mod" {
			change[name] = strings.ReplaceAll(files[name], "hello from forge-ci-e2e", reviewedGreeting)
			if change[name] == files[name] {
				t.Fatal("expected the original Go greeting fixture")
			}
		}
	}
}

func (consumer hostedConsumer) snapshot(t *testing.T, d *live.GitHubDriver, review live.RunResult, merge string, files, change map[string]string, pkg *live.ScratchPackage) (live.RunResult, string) {
	t.Helper()
	ctx, repo, private := workContext(t), review.Repo, consumer.private
	dispatch, err := d.DispatchGitHubSnapshot(ctx, repo, private, "snapshot.yml")
	if err != nil {
		t.Fatalf("dispatch development snapshot: %v", err)
	}
	snapshot := lifecycleRun(t, d, repo, merge, live.Trigger{Kind: "workflow_dispatch", Workflow: "snapshot.yml"})
	if snapshot.ID != dispatch {
		t.Fatal("snapshot run differs from dispatch receipt")
	}
	hostedInventory(t, d, review, snapshot)
	dir := t.TempDir()
	if err = d.GitHubHistory(ctx, repo, private, dir); err != nil {
		t.Fatal(err)
	}
	git := hostedHistoryGit(t, dir)
	if git("rev-parse", "refs/heads/main") != merge || git("rev-parse", "refs/heads/development") != review.HeadSHA ||
		git("tag", "--list") != "" {
		t.Fatal("snapshot changed the reviewed history")
	}
	if consumer.metaHistory {
		// Exclude the reviewed change and the rendered consumer beneath it.
		const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
		trees := git("log", "--format=%T", review.HeadSHA+"^^")
		if trees != strings.TrimSpace(strings.Repeat(emptyTree+"\n", 600)) ||
			git("rev-list", "--count", "--first-parent", review.HeadSHA+"^^") != "600" {
			t.Fatal("expected 600 empty ancestors beneath the rendered consumer")
		}
	}
	if len(strings.Split(git("ls-tree", "-r", "--name-only", merge), "\n")) != len(files) {
		t.Fatal("unexpected files in the release request tree")
	}
	for name, content := range files {
		if reviewed, ok := change[name]; ok {
			content = reviewed
		}
		if git("cat-file", "blob", merge+":"+name) != content {
			t.Fatalf("unexpected release input at %s", name)
		}
	}
	epoch, err := strconv.ParseInt(git("show", "-s", "--format=%ct", review.HeadSHA), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if consumer.maven {
		consumer.checkMavenSnapshot(t, d, pkg, snapshot, review.HeadSHA, epoch)
	} else {
		hostedSnapshotFiles(t, d, snapshot, review.HeadSHA, epoch, private)
	}

	return snapshot, dir
}

func checkHostedBootstrap(t *testing.T, d *live.GitHubDriver, release live.RunResult) {
	t.Helper()
	steps, err := d.GitHubPlanSteps(workContext(t), release)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"Checkout only the approved engine before consumer or private steps",
		"Consume canonical CLI from the independently pinned engine checkout",
		"Validate release workflow provider",
		"Refuse PR-context trigger (publish/release secrets in scope)",
	} {
		i := slices.Index(steps, name)
		if i < 0 {
			t.Fatalf("release plan did not complete %q in order", name)
		}
		steps = steps[i+1:]
	}
}

func hostedHistoryGit(t *testing.T, dir string) func(...string) string {
	t.Helper()

	return func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(workContext(t), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
		if args[0] == "cat-file" {
			return string(out)
		}

		return strings.TrimSpace(string(out))
	}
}

func (consumer hostedConsumer) files(t *testing.T, allowed string, pub []byte) map[string]string {
	t.Helper()
	engine, sha := requiredEnv(t, "LAYER_REPO"), requiredEnv(t, "ENGINE_REF")
	source, err := live.FreezeSelfBuild(workContext(t), os.Getenv("FORGE_CI_TEST_SOURCE"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(engine) ||
		!regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) || source.SHA != sha {
		t.Fatal("expected the approved published engine at the frozen checkout's exact HEAD")
	}

	return consumer.renderFiles(t, engine, sha, allowed, pub)
}

func (consumer hostedConsumer) renderFiles(t *testing.T, engine, sha, allowed string, pub []byte) map[string]string {
	t.Helper()
	family, pin, decl := "go", "GO_IMAGE", snapshotDeclaration
	outputs, releaseInputs, scans := "publish-files: true\n      publish-containers: false", "release-attach-artifacts: release-artifacts/*/cli-*", ""
	if consumer.maven {
		family, pin, decl = "java", "RUNTIME_IMAGE_JAVA", hostedMavenDeclaration
		outputs, releaseInputs = "publish-files: false\n      publish-containers: true", ""
		if consumer.scans {
			scans = "CODE_SCANNING_TOKEN: ${{ secrets.CODE_SCANNING_TOKEN }}"
		}
	}
	if consumer.meta() {
		// Keep the reviewed Go snapshot independent of the fileless release.
		outputs += "\n      artifacts-config: .forge-ci/snapshot.yml"
		decl = "sign:\n  method: sigstore\n" + metaDeclaration
		releaseInputs = fmt.Sprintf("release-draft: %t\n      changelog-creator: git-cliff\n      changelog-skip-version-bump: true", consumer.metaDraft)
	}
	render := strings.NewReplacer("@ENGINE@", engine, "@SHA@", sha, "@BASE@", pinnedImage(t, "RUNTIME_IMAGE"),
		"@FULL@", pinnedImage(t, "RUNTIME_IMAGE_FULL"), "@TOOLCHAIN@", "runtime-image-"+family+": "+pinnedImage(t, pin),
		"@OUTPUTS@", outputs, "@RELEASE_INPUTS@", releaseInputs, "@SCANS@", scans,
		"@LINT@", pinnedImage(t, "NANOLINTER_IMAGE"), "@KEY@", fmt.Sprintf("%x", sha256.Sum256(pub)))

	files := map[string]string{
		".forge-ci/allowed_signers": allowed,
		".forge-ci/artifacts.yml": strings.Replace(decl, "  method: sigstore", `  method: kms
  key: env://COSIGN_KEY
  transparency: none
git-signing:
  method: ssh`, 1),
		".github/workflows/pullrequest.yml": render.Replace(`name: Review
on: pull_request
permissions: {}
jobs:
  review:
    permissions:
      contents: read
      actions: read
    uses: @ENGINE@/.github/workflows/pullrequest-orchestrator.yml@@SHA@
    with:
      runtime-image: @BASE@
      nanolinter-image: @LINT@
`),
		".github/workflows/snapshot.yml": render.Replace(`name: Development
on: workflow_dispatch
permissions: {}
jobs:
  snapshot:
    permissions:
      actions: read
      contents: read
      packages: write
    uses: @ENGINE@/.github/workflows/release-snapshot-orchestrator.yml@@SHA@
    with:
      branch: development
      @OUTPUTS@
      runtime-image: @BASE@
      runtime-image-full: @FULL@
      @TOOLCHAIN@
`),
		".github/workflows/release-workflow.yml": render.Replace(`name: Release
on:
  push:
    tags: ['release-request/v*']
permissions: {}
jobs:
  release:
    permissions:
      contents: write
      actions: read
      packages: write
      id-token: write
    uses: @ENGINE@/.github/workflows/release-orchestrator.yml@@SHA@
    with:
      branch: main
      release-require-allowlisted-signer: true
      @RELEASE_INPUTS@
      runtime-image: @BASE@
      runtime-image-full: @FULL@
      @TOOLCHAIN@
      bot-name: Forge CI E2E
      bot-email: forge-ci-e2e@example.invalid
      cosign-public-key: ${{ vars.COSIGN_PUBLIC_KEY }}
      cosign-public-key-sha256: '@KEY@'
    secrets:
      RELEASE_TOKEN: ${{ secrets.RELEASE_TOKEN }}
      RELEASE_SSH_SIGNING_KEY: ${{ secrets.RELEASE_SSH_SIGNING_KEY }}
      RELEASE_COSIGN_PRIVATE_KEY: ${{ secrets.RELEASE_COSIGN_PRIVATE_KEY }}
      RELEASE_COSIGN_PASSPHRASE: ${{ secrets.RELEASE_COSIGN_PASSPHRASE }}
      @SCANS@
`),
	}
	if consumer.meta() {
		files[".forge-ci/snapshot.yml"] = snapshotDeclaration
	}

	return files
}

func (consumer hostedConsumer) matchesMetaRelease(release *github.RepositoryRelease, notes string) bool {
	notes = strings.TrimSpace(notes)

	return release.GetID() > 0 && release.GetTagName() == releaseTag && release.GetDraft() == consumer.metaDraft &&
		!release.GetPrerelease() && (release.PublishedAt == nil) == consumer.metaDraft && notes != "" && strings.TrimSpace(release.GetBody()) == notes &&
		release.Assets != nil && len(release.Assets) == 0
}

func TestOfflineHostedMetaDraft(t *testing.T) {
	consumer := hostedConsumer{metaDraft: true}
	checkMetaCaller(t, consumer)
	checkMetaPublication(t, consumer)
}

func TestOfflineHostedMetaHistory(t *testing.T) {
	consumer := hostedConsumer{metaHistory: true}
	checkMetaCaller(t, consumer)
	checkMetaPublication(t, consumer)
}

func checkMetaCaller(t *testing.T, consumer hostedConsumer) {
	t.Helper()
	for _, pin := range []string{"RUNTIME_IMAGE", "RUNTIME_IMAGE_FULL", "GO_IMAGE", "NANOLINTER_IMAGE"} {
		t.Setenv("FORGE_CI_E2E_"+pin, "example.invalid/tool@sha256:"+strings.Repeat("a", 64))
	}
	files := consumer.renderFiles(t, "example/engine", strings.Repeat("b", 40), "allowed", nil)
	inputs := func(workflow, job string) map[string]string {
		t.Helper()
		var caller struct {
			Jobs map[string]struct {
				With map[string]string `yaml:"with"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal([]byte(files[".github/workflows/"+workflow+".yml"]), &caller); err != nil {
			t.Fatal(err)
		}

		return caller.Jobs[job].With
	}
	snapshot := inputs("snapshot", "snapshot")
	release := inputs("release-workflow", "release")
	if files[snapshot["artifacts-config"]] != snapshotDeclaration || !strings.HasSuffix(files[".forge-ci/artifacts.yml"], metaDeclaration) ||
		release["release-draft"] != strconv.FormatBool(consumer.metaDraft) || release["changelog-skip-version-bump"] != "true" ||
		release["changelog-creator"] != "git-cliff" || release["release-attach-artifacts"] != "" {
		t.Fatal("expected a Go snapshot followed by a tag-only meta release")
	}
}

func checkMetaPublication(t *testing.T, consumer hostedConsumer) {
	t.Helper()
	release := github.RepositoryRelease{ID: 1, TagName: releaseTag, Draft: consumer.metaDraft, Body: new("notes"), Assets: []*github.ReleaseAsset{}}
	if consumer.metaHistory {
		release.PublishedAt = &github.Timestamp{}
	}
	if !consumer.matchesMetaRelease(&release, "notes\n") {
		t.Fatal("rejected fileless release")
	}
	for name, change := range map[string]func(*github.RepositoryRelease){
		"fallback": func(r *github.RepositoryRelease) {
			r.Body = new("# Release " + releaseTag + "\n\nRelease created from commit " + strings.Repeat("a", 40) + "\n")
		},
		"wrong draft flag": func(r *github.RepositoryRelease) { r.Draft = !r.Draft },
		"prerelease":       func(r *github.RepositoryRelease) { r.Prerelease = true },
		"publication time": func(r *github.RepositoryRelease) {
			if r.PublishedAt == nil {
				r.PublishedAt = &github.Timestamp{}
			} else {
				r.PublishedAt = nil
			}
		},
		"no notes": func(r *github.RepositoryRelease) { r.Body = new(" \n") },
		"unknown":  func(r *github.RepositoryRelease) { r.Assets = nil },
		"attached": func(r *github.RepositoryRelease) { r.Assets = []*github.ReleaseAsset{{}} },
	} {
		invalid := release
		change(&invalid)
		if consumer.matchesMetaRelease(&invalid, "notes") {
			t.Errorf("accepted %s", name)
		}
	}
}

func hostedInventory(t *testing.T, d *live.GitHubDriver, expected ...live.RunResult) *github.RepositoryRelease {
	t.Helper()
	repo := expected[0].Repo
	runs, tags, releases, err := d.GitHubLifecycleInventory(workContext(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != len(expected) {
		t.Fatalf("got %d runs, want %d", len(runs), len(expected))
	}
	for i, want := range expected {
		ref := []string{hostedDevelopment, "main", hostedRequest}[i]
		if !slices.ContainsFunc(runs, func(run *github.WorkflowRun) bool {
			return originalHostedRun(run, want, ref)
		}) {
			t.Fatalf("missing original successful run %s at %s@%s", want.ID, ref, want.HeadSHA)
		}
	}
	if len(expected) < 3 {
		if len(tags) != 0 || len(releases) != 0 {
			t.Fatal("publication before the signed request")
		}

		return nil
	}
	if len(tags) != 2 || len(releases) != 1 || releases[0].GetTagName() != releaseTag {
		t.Fatal("expected two tags and one release for the final tag")
	}

	return releases[0]
}

func originalHostedRun(run *github.WorkflowRun, want live.RunResult, ref string) bool {
	return strconv.FormatInt(run.GetID(), 10) == want.ID && run.GetRunAttempt() == 1 &&
		run.GetStatus() == "completed" && run.GetConclusion() == "success" &&
		run.GetHeadSHA() == want.HeadSHA && run.GetHeadBranch() == ref && run.GetHeadRepository().GetID() == want.Repo.ID
}

func TestOfflineGitHubOriginalHostedRun(t *testing.T) {
	want := live.RunResult{ID: "7", HeadSHA: "head", Repo: live.Repo{ID: 42}}
	run := &github.WorkflowRun{
		ID: new(int64(7)), RunAttempt: new(1), Status: new("completed"), Conclusion: new("success"),
		HeadSHA: &want.HeadSHA, HeadBranch: new(hostedDevelopment), HeadRepository: &github.Repository{ID: &want.Repo.ID},
	}
	if !originalHostedRun(run, want, hostedDevelopment) {
		t.Fatal("rejected original successful review")
	}
	run.RunAttempt = new(2)
	if originalHostedRun(run, want, hostedDevelopment) {
		t.Fatal("accepted successful rerun with the original ID and head")
	}
}

func hostedSnapshotFiles(t *testing.T, d *live.GitHubDriver, run live.RunResult, head string, epoch int64, private bool) {
	t.Helper()
	archive := func(name string) []byte {
		t.Helper()
		data, err := d.GitHubRunArchive(workContext(t), run, name, private)
		if err != nil {
			t.Fatalf("snapshot %s: %v", name, err)
		}

		return data
	}
	jsonFile := func(name, file string) []byte {
		t.Helper()
		files, err := live.ReadArtifactZip(archive(name), "", map[string]int64{file: 1 << 20}, 1<<20)
		if err != nil {
			t.Fatal(err)
		}

		return files[file]
	}
	out := live.SnapshotArtifacts{
		Epoch: epoch, Plan: jsonFile("snapshot-images-inputs", "snapshot-plan.json"),
		Receipts: jsonFile("snapshot-images", "container-images.json"),
		Bundle:   archive("snapshot-images-files-cli-0.0.0-snapshot-development-" + head[:7]),
	}
	const root = "cli/"
	checkSnapshotFiles(t, out, root, hostedDevelopment, head)
	files, err := live.ReadArtifactZip(out.Bundle, "", map[string]int64{
		root + "snapshot-files.json":         16 << 10,
		root + "linux-amd64/cli-linux-amd64": 16 << 20,
		root + "linux-arm64/cli-linux-arm64": 16 << 20,
	}, 32<<20)
	if err != nil {
		t.Fatal(err)
	}
	for path, data := range files {
		if path != root+"snapshot-files.json" && !bytes.Contains(data, []byte(reviewedGreeting)) {
			t.Fatalf("snapshot %s lacks the reviewed change", path)
		}
	}
}

func (consumer hostedConsumer) releaseFiles(t *testing.T, d *live.GitHubDriver, repo live.Repo, release *github.RepositoryRelease, final, key string) string {
	t.Helper()
	dir := t.TempDir()
	if err := d.GitHubDelivery(workContext(t), repo, release, dir, consumer.private); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"checksums.sha256", "slsa-provenance.intoto.json"} {
		path := filepath.Join(dir, name)
		if err := live.VerifyCosignBlob(workContext(t), path, path+".sigstore.json", key); err != nil {
			t.Fatal(err)
		}
	}
	sums := readFixtureBytes(t, filepath.Join(dir, "checksums.sha256"))
	statement := readFixtureBytes(t, filepath.Join(dir, "slsa-provenance.intoto.json"))
	checkSource(t, statement, "https://github.com/"+repo.Owner+"/"+repo.Name, releaseTag, final)
	if consumer.maven {
		if err := live.VerifyGitHubSubjects(dir, sums, statement, []string{"image-provenance.intoto.json"}); err != nil {
			t.Fatal(err)
		}

		return dir
	}
	binaries := []string{"cli-linux-amd64", "cli-linux-arm64"}
	if err := live.VerifyGitHubSubjects(dir, sums, statement, binaries); err != nil {
		t.Fatal(err)
	}
	for i, name := range binaries {
		data := readFixtureBytes(t, filepath.Join(dir, name))
		if err := live.VerifyStaticELF(data, []elf.Machine{elf.EM_X86_64, elf.EM_AARCH64}[i]); err != nil || !bytes.Contains(data, []byte(reviewedGreeting)) {
			t.Fatalf("expected reviewed Go executable %s: %v", name, err)
		}
	}

	return dir
}
