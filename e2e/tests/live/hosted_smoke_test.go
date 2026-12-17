// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/json"
	"fmt"
	"io"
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
)

const smokeWorkflow = live.SmokeWorkflow
const smokeArchiveLimit = 256 << 10

// SHA-256 of examples/hosted-build/github-actions/forge-ci-hosted-smoke.yml
// at the reviewed public hanklankorg/fci-forge-ci revision, independent of the CLI checkout.
const publicSmokeRevision = "a7ded29b202bace1dc49a4125eca89cb158cd225"
const publicSmokeDigest = "a01a9cc4beb9fefa686e7d11fe3958652733a372662dc44a0d009c89c105a718"

func smokeLeaves(publicRevision string, public, macOS bool) []string {
	if public {
		if publicRevision != publicSmokeRevision || macOS {
			return nil
		}

		return []string{"public-darwin-amd64", "public-darwin-arm64"}
	}
	if macOS {
		return []string{"linux-amd64", "darwin-arm64", "darwin-amd64"}
	}

	return []string{"linux-amd64"}
}

func approvedSmokeWorkflow(body []byte) bool {
	return fmt.Sprintf("%x", sha256.Sum256(body)) == publicSmokeDigest
}

func smokeLabel(target string) string {
	return map[string]string{"linux/amd64": "ubuntu-latest", "darwin/arm64": "macos-15", "darwin/amd64": "macos-15-intel"}[target]
}

type smokeDispatch struct {
	Repository string `json:"repository"`
	RepoID     int64  `json:"repository_id"`
	Commit     string `json:"workflow_commit"`
	Target     string `json:"target"`
	Request    string `json:"request_id"`
	Run        int64  `json:"run_id"`
	Workflow   int64  `json:"workflow_id"`
}

type smokeResult struct {
	smokeDispatch
	Attempt  int    `json:"attempt"`
	Job      int64  `json:"job_id"`
	Artifact int64  `json:"artifact_id"`
	Archive  string `json:"archive_sha256"`
	Binary   string `json:"binary_sha256"`
	Size     int    `json:"archive_bytes"`
}

func TestHostedBuild_Smoke(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		revision, public := os.LookupEnv("FORGE_CI_E2E_PUBLIC_DARWIN_SMOKE")
		targets := smokeLeaves(revision, public, os.Getenv("FORGE_CI_E2E_HOSTED_MACOS") == "1")
		if len(targets) == 0 {
			t.Fatal("public Darwin smoke requires the approved revision and no private macOS opt-in")
		}
		binary := buildLabCLI(t)
		path := filepath.Join(os.Getenv("FORGE_CI_TEST_SOURCE"), "examples", "hosted-build", "github-actions", smokeWorkflow)
		cmd := exec.CommandContext(workContext(t), binary, "hosted", "init")
		cmd.Env = []string{"NO_COLOR=1"}
		body, err := cmd.Output()
		if err != nil || !bytes.Equal(body, readFixtureBytes(t, path)) {
			t.Fatalf("hosted init differs from the frozen workflow: %v", err)
		}
		if public && !approvedSmokeWorkflow(body) {
			t.Fatalf("workflow differs from approved public revision %s", revision)
		}
		driver := openGitHubDriver(t)
		for _, name := range targets {
			t.Run(liveCase(t, name), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(workContext(t), 12*time.Minute)
				defer cancel()
				repo := live.NewScratchRepo(ctx, t, driver, "smoke", live.RepoOpts{Private: !public})
				if err := driver.CheckSmokeRepo(ctx, repo, public); err != nil {
					t.Fatal(err)
				}
				// Start a fresh history containing only the reviewed workflow.
				head, err := driver.PushTree(ctx, repo, t.TempDir(), live.Trigger{Kind: live.TriggerPush,
					Overlays: map[string]string{".github/workflows/" + smokeWorkflow: string(body)}})
				if err != nil {
					t.Fatal(err)
				}
				target := strings.Replace(strings.TrimPrefix(name, "public-"), "-", "/", 1)
				t.Logf("public=%t approved_public_revision=%s repo=%d commit=%s target=%s", public, revision, repo.ID, head, target)
				runHostedSmoke(ctx, t, driver, repo, binary, head, target, public)
			})
		}
	})
}

func runHostedSmoke(ctx context.Context, t *testing.T, driver *live.GitHubDriver, repo live.Repo, binary, head, target string, public bool) {
	t.Helper()
	dir := t.TempDir()
	if root := os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR"); root != "" {
		var err error
		dir, err = os.MkdirTemp(root, "hosted-smoke-") //nolint:usetesting // Keep both receipts and the archive after cleanup.
		if err != nil {
			t.Fatal(err)
		}
	}
	dispatch, err := driver.DispatchSmoke(ctx, repo, binary, dir, head, target, public)
	if err != nil {
		t.Fatal(err)
	}
	var sent smokeDispatch
	if json.Unmarshal(dispatch, &sent) != nil || sent.Repository != repo.Owner+"/"+repo.Name || sent.RepoID != repo.ID ||
		sent.Commit != head || sent.Target != target || len(sent.Request) != 32 || min(sent.Run, sent.Workflow) <= 0 {
		t.Fatal("wrong hosted dispatch receipt")
	}
	t.Logf("https://github.com/%s/actions/runs/%d repo=%d commit=%s request=%s", sent.Repository, sent.Run, repo.ID, head, sent.Request)
	if err = os.WriteFile(filepath.Join(dir, "dispatch.json"), dispatch, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := driver.FetchSmoke(ctx, binary, dir)
	if err != nil {
		inventory := driver.SmokeFailureInventory(ctx, repo, sent.Run, head, sent.Request, smokeLabel(target), public)
		t.Fatalf("%v; GitHub run %d: %s", err, sent.Run, inventory)
	}
	got := verifySmokeResult(t, sent, result, filepath.Join(dir, "artifact.zip"))
	run, err := driver.SmokeRun(ctx, repo, sent.Run, public)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesSmokeRun(sent, run) {
		t.Fatalf("GitHub run %d does not match the first dispatch of %s at %s", sent.Run, smokeWorkflow, head)
	}
	jobs, artifacts, err := driver.RunInventory(ctx, live.RunResult{Repo: repo, ID: strconv.FormatInt(sent.Run, 10), HeadSHA: head})
	if err != nil {
		t.Fatal(err)
	}
	if !matchesSmokeInventory(got, jobs, artifacts) {
		t.Fatalf("receipt job %d or artifact %d disagrees with GitHub run %d (%d jobs, %d artifacts)", got.Job, got.Artifact, sent.Run, len(jobs), len(artifacts))
	}
	if err = os.WriteFile(filepath.Join(dir, "receipt.json"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("target=%s attempt=1 job=%d artifact=%d zip=%s executable=%s", sent.Target, got.Job, got.Artifact, got.Archive, got.Binary)
}

func matchesSmokeRun(sent smokeDispatch, run *github.WorkflowRun) bool {
	return run.GetID() == sent.Run && run.GetRepository().GetID() == sent.RepoID &&
		run.GetWorkflowID() == sent.Workflow && run.GetPath() == ".github/workflows/"+smokeWorkflow &&
		run.GetEvent() == "workflow_dispatch" && run.GetDisplayTitle() == "Forge CI hosted smoke "+sent.Request &&
		run.GetHeadSHA() == sent.Commit && run.GetRunAttempt() == 1 &&
		run.GetStatus() == "completed" && run.GetConclusion() == "success"
}

// RunInventory already checks the job's run, commit, attempt and success.
func matchesSmokeInventory(got smokeResult, jobs []*github.WorkflowJob, artifacts []*github.Artifact) bool {
	if len(jobs) != 1 || len(artifacts) != 1 {
		return false
	}
	job, artifact := jobs[0], artifacts[0]
	label := smokeLabel(got.Target)

	return job.GetID() == got.Job && job.GetName() == "Forge CI hosted artifact round trip" &&
		githubHostedRunner(job, label) &&
		artifact.GetID() == got.Artifact && artifact.GetName() == "hosted-smoke-"+got.Request &&
		artifact.Expired != nil && !artifact.GetExpired() && got.Size > 0 && got.Size <= smokeArchiveLimit &&
		artifact.GetSizeInBytes() == int64(got.Size) && artifact.GetDigest() == "sha256:"+got.Archive
}

func TestOfflineHostedSmoke_PublicAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		revision      string
		public, macOS bool
		want          []string
	}{
		{"", false, false, []string{"linux-amd64"}},
		{"", false, true, []string{"linux-amd64", "darwin-arm64", "darwin-amd64"}},
		{publicSmokeRevision, true, false, []string{"public-darwin-amd64", "public-darwin-arm64"}},
		{publicSmokeRevision, true, true, nil},
		{"", true, false, nil},
		{"1", true, false, nil},
		{strings.Repeat("a", 40), true, false, nil},
	} {
		if got := smokeLeaves(tc.revision, tc.public, tc.macOS); !slices.Equal(got, tc.want) {
			t.Errorf("revision=%q public=%t macOS=%t: got %v, want %v", tc.revision, tc.public, tc.macOS, got, tc.want)
		}
	}
	body := readFixtureBytes(t, filepath.Join("..", "..", "..", "examples", "hosted-build", "github-actions", smokeWorkflow))
	if !approvedSmokeWorkflow(body) || approvedSmokeWorkflow(append(body, '\n')) {
		t.Fatal("public smoke must admit only the reviewed workflow bytes")
	}
}

func TestOfflineHostedSmoke_ReceiptReadback(t *testing.T) {
	t.Parallel()
	got := smokeResult{
		smokeDispatch: smokeDispatch{RepoID: 1, Run: 2, Workflow: 3, Commit: "head", Request: "nonce", Target: "darwin/arm64"},
		Job:           4, Artifact: 5, Size: 128, Archive: "digest",
	}
	run := &github.WorkflowRun{
		ID: new(int64(2)), Repository: &github.Repository{ID: new(int64(1))}, WorkflowID: new(int64(3)),
		Path: new(".github/workflows/forge-ci-hosted-smoke.yml"), Event: new("workflow_dispatch"),
		DisplayTitle: new("Forge CI hosted smoke nonce"), HeadSHA: new("head"), RunAttempt: new(1),
		Status: new("completed"), Conclusion: new("success"),
	}
	jobs := []*github.WorkflowJob{{
		ID: new(int64(4)), Name: new("Forge CI hosted artifact round trip"), RunnerGroupName: new("GitHub Actions"), Labels: []string{"macos-15"},
	}}
	artifacts := []*github.Artifact{{
		ID: new(int64(5)), Name: new("hosted-smoke-nonce"), SizeInBytes: new(int64(128)), Digest: new("sha256:digest"), Expired: new(false),
	}}
	if !matchesSmokeRun(got.smokeDispatch, run) || !matchesSmokeInventory(got, jobs, artifacts) {
		t.Fatal("rejected matching GitHub evidence")
	}
	intel, intelJob := got, *jobs[0]
	intel.Target, intelJob.Labels = "darwin/amd64", []string{"macos-15-intel"}
	if !matchesSmokeInventory(intel, []*github.WorkflowJob{&intelJob}, artifacts) {
		t.Fatal("rejected matching Intel runner")
	}
	for _, tc := range []struct {
		name   string
		change func(*smokeResult)
	}{
		{"wrong_workflow", func(r *smokeResult) { r.Workflow++ }},
		{"wrong_commit", func(r *smokeResult) { r.Commit = "other" }},
		{"wrong_request", func(r *smokeResult) { r.Request = "other" }},
		{"wrong_job", func(r *smokeResult) { r.Job++ }},
		{"wrong_target", func(r *smokeResult) { r.Target = "darwin/amd64" }},
		{"wrong_artifact", func(r *smokeResult) { r.Artifact++ }},
		{"wrong_digest", func(r *smokeResult) { r.Archive = "other" }},
		{"wrong_size", func(r *smokeResult) { r.Size++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := got
			tc.change(&other)
			if matchesSmokeRun(other.smokeDispatch, run) && matchesSmokeInventory(other, jobs, artifacts) {
				t.Fatal("accepted a receipt inconsistent with GitHub")
			}
		})
	}
	run.RunAttempt = new(2)
	if matchesSmokeRun(got.smokeDispatch, run) {
		t.Fatal("accepted a rerun")
	}
	if matchesSmokeInventory(got, jobs, []*github.Artifact{artifacts[0], {ID: new(int64(6))}}) {
		t.Fatal("accepted an extra artifact")
	}
	for _, labels := range [][]string{nil, {"macos-15-intel"}, {"macos-15", "self-hosted"}} {
		job := *jobs[0]
		job.Labels = labels
		if matchesSmokeInventory(got, []*github.WorkflowJob{&job}, artifacts) {
			t.Errorf("accepted labels %v", labels)
		}
	}
	job := *jobs[0]
	job.RunnerGroupName = new("other")
	if matchesSmokeInventory(got, []*github.WorkflowJob{&job}, artifacts) {
		t.Error("accepted a different runner group")
	}
	for _, expired := range []*bool{nil, new(true)} {
		item := *artifacts[0]
		item.Expired = expired
		if matchesSmokeInventory(got, jobs, []*github.Artifact{&item}) {
			t.Error("accepted expired artifact or missing expiration")
		}
	}
	for _, size := range []int{0, smokeArchiveLimit, smokeArchiveLimit + 1} {
		item := *artifacts[0]
		item.SizeInBytes = new(int64(size))
		got.Size = size
		if matchesSmokeInventory(got, jobs, []*github.Artifact{&item}) != (size == smokeArchiveLimit) {
			t.Errorf("wrong archive size decision for %d bytes", size)
		}
	}
}

func TestOfflineHostedSmoke_RunnerEvidence(t *testing.T) {
	t.Parallel()
	const linux = "arch=x86_64\nkernel=Linux"
	const arm = "arch=arm64\nkernel=Darwin"
	const intel = "arch=x86_64\nkernel=Darwin"
	const prefix = "request=nonce\nrun=2\nattempt=1\ncommit=head\nhosting=github-hosted\n"
	for _, tc := range []struct {
		name, target, platform, version string
		want                            bool
	}{
		{"ubuntu", "linux/amd64", linux, "24.04\n", true},
		{"apple_silicon", "darwin/arm64", arm, "15.7.1\n", true},
		{"intel", "darwin/amd64", intel, "15.7\n", true},
		{"wrong_major", "darwin/arm64", arm, "14.7\n", false},
		{"empty", "linux/amd64", linux, "\n", false},
		{"short_minor", "linux/amd64", linux, "24.4\n", false},
		{"extra_line", "darwin/amd64", intel, "15.7\nextra\n", false},
		{"unterminated", "linux/amd64", linux, "24.04", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := smokeDispatch{Target: tc.target, Request: "nonce", Run: 2, Commit: "head"}
			runner := prefix + tc.platform + "\nversion=" + tc.version
			if matchesSmokeRunner(sent, tc.platform, runner) != tc.want {
				t.Errorf("unexpected runner verdict for %q", runner)
			}
		})
	}
}

func TestOfflineHostedSmoke_ELFExecutable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind  elf.Type
		entry uint64
		want  bool
	}{
		{elf.ET_EXEC, 4096, true},
		{elf.ET_DYN, 4096, true},
		{elf.ET_DYN, 0, false},
		{elf.ET_REL, 4096, false},
	} {
		header := elf.FileHeader{Class: elf.ELFCLASS64, Machine: elf.EM_X86_64, Type: tc.kind, Entry: tc.entry}
		if smokeELF(header) != tc.want {
			t.Errorf("unexpected executable verdict for %s entry %d", tc.kind, tc.entry)
		}
	}
}

func verifySmokeResult(t *testing.T, sent smokeDispatch, result []byte, path string) smokeResult {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	archive, err := io.ReadAll(io.LimitReader(f, smokeArchiveLimit+1))
	if err != nil || len(archive) > smokeArchiveLimit {
		t.Fatalf("unreadable or oversized hosted archive: %v", err)
	}
	var got smokeResult
	if json.Unmarshal(result, &got) != nil || got.smokeDispatch != sent || got.Attempt != 1 || min(got.Job, got.Artifact) <= 0 ||
		len(archive) != got.Size || got.Archive != fmt.Sprintf("%x", sha256.Sum256(archive)) {
		t.Fatal("hosted fetch did not preserve the dispatched identity or archive")
	}
	files, err := live.ReadArtifactZip(archive, "", map[string]int64{"runner.txt": 1024, "payload.txt": 128, "smoke": smokeArchiveLimit}, smokeArchiveLimit)
	if err != nil || string(files["payload.txt"]) != "forge-ci hosted artifact smoke\n" ||
		got.Binary != fmt.Sprintf("%x", sha256.Sum256(files["smoke"])) {
		t.Fatalf("unexpected hosted payload or executable: %v", err)
	}
	platform := smokePlatform(t, sent.Target, files["smoke"])
	if !matchesSmokeRunner(sent, platform, string(files["runner.txt"])) {
		t.Fatal("runner evidence disagrees with dispatch")
	}

	return got
}

func matchesSmokeRunner(sent smokeDispatch, platform, runner string) bool {
	prefix := fmt.Sprintf("request=%s\nrun=%d\nattempt=1\ncommit=%s\nhosting=github-hosted\n%s\nversion=", sent.Request, sent.Run, sent.Commit, platform)
	version, ok := strings.CutPrefix(runner, prefix)
	if !ok {
		return false
	}
	if sent.Target == "linux/amd64" {
		return regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\n$`).MatchString(version)
	}

	return regexp.MustCompile(`^15\.[0-9]+(?:\.[0-9]+)?\n$`).MatchString(version)
}

func smokeELF(header elf.FileHeader) bool {
	return header.Machine == elf.EM_X86_64 && header.Class == elf.ELFCLASS64 &&
		(header.Type == elf.ET_EXEC || header.Type == elf.ET_DYN) && header.Entry != 0
}

// Inspect the retrieved executable without running it on the controller.
func smokePlatform(t *testing.T, target string, data []byte) string {
	t.Helper()
	if target == "linux/amd64" {
		file, err := elf.NewFile(bytes.NewReader(data))
		if err != nil || !smokeELF(file.FileHeader) {
			t.Fatal("expected a 64-bit x86 ELF executable with an entry point")
		}

		return "arch=x86_64\nkernel=Linux"
	}
	file, err := macho.NewFile(bytes.NewReader(data))
	if err != nil || file.Type != macho.TypeExec {
		t.Fatal("expected a Mach-O executable")
	}
	if target == "darwin/arm64" && file.Cpu == macho.CpuArm64 {
		return "arch=arm64\nkernel=Darwin"
	}
	if target != "darwin/amd64" || file.Cpu != macho.CpuAmd64 {
		t.Fatal("wrong Mach-O architecture")
	}

	return "arch=x86_64\nkernel=Darwin"
}
