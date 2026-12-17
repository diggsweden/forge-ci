// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

func githubOverlays(t *testing.T) map[string]string {
	t.Helper()
	ref, err := live.ResolveEngineRef(workContext(t))
	if err != nil {
		t.Fatal(err)
	}
	layerRepo := strings.TrimSpace(os.Getenv("FORGE_CI_E2E_LAYER_REPO"))
	if layerRepo == "" {
		layerRepo = "diggsweden/forge-ci"
	}
	files, err := live.RenderWorkflowOverlays(live.WorkflowSpec{
		Forge: "github", LayerRepo: layerRepo, EngineRef: ref, ProjectType: "go", ArtifactName: "e2e-go-cli",
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

func openGitHubDriver(t *testing.T) *live.GitHubDriver {
	t.Helper()
	if suite.work().Err() != nil {
		t.Fatal("live suite interrupted")
	}

	path := strings.TrimSpace(os.Getenv("FORGE_CI_E2E_GITHUB_CONTEXT"))
	if path == "" {
		path = strings.TrimSpace(os.Getenv("FORGE_LAB_GITHUB_CONTEXT"))
	}
	if path == "" {
		t.Skip("run inside forge-labctl github run or set FORGE_CI_E2E_GITHUB_CONTEXT")
	}

	doc, err := live.LoadGitHubContext(path)
	if err != nil {
		t.Fatalf("load github context: %v", err)
	}

	orgIDRaw := strings.TrimSpace(os.Getenv("FORGE_CI_E2E_GITHUB_ORG_ID"))
	if orgIDRaw == "" {
		t.Skip("FORGE_CI_E2E_GITHUB_ORG_ID not set; skipping hosted GitHub scenario")
	}

	orgID, err := strconv.ParseInt(orgIDRaw, 10, 64)
	if err != nil {
		t.Fatalf("parse FORGE_CI_E2E_GITHUB_ORG_ID: %v", err)
	}

	driver, err := live.NewGitHubDriver(workContext(t), doc, orgID)
	if err != nil {
		t.Fatalf("open github driver: %v", err)
	}
	t.Cleanup(driver.Close)

	return driver
}

// TestGitHub_SARIFUpload exercises PR quality scanning and SARIF upload on a
// hosted GitHub session when FORGE_CI_E2E_GITHUB_CONTEXT is configured.
func TestGitHub_SARIFUpload(t *testing.T) {
	t.Run(liveCase(t, "github"), githubSARIFUpload)
}

func githubSARIFUpload(t *testing.T) {
	driver := openGitHubDriver(t)

	run := live.RunScenario(workContext(t), t, driver, live.Scenario{
		Label:      "gh-sarif",
		Vars:       map[string]string{"RUNTIME_IMAGE": pinnedImage(t, "RUNTIME_IMAGE"), "NANOLINTER_IMAGE": pinnedImage(t, "NANOLINTER_IMAGE")},
		FixtureDir: fixturePath(t, "go-cli"),
		Trigger: live.Trigger{
			Kind:       live.TriggerPR,
			Workflow:   "pullrequest.yml",
			BaseBranch: "main",
			Branch:     "e2e-sarif",
			Overlays:   githubOverlays(t),
			Timeout:    20 * time.Minute,
		},
	})
	ctx, cancel := context.WithTimeout(workContext(t), 2*time.Minute)
	defer cancel()
	if err := driver.VerifySARIF(ctx, run); err != nil {
		t.Fatal(err)
	}
	requirePRQuality(t, driver, run)
}

func requirePRQuality(t *testing.T, driver *live.GitHubDriver, run live.RunResult, builds ...string) {
	t.Helper()
	jobs, err := driver.SelfBuildJobs(workContext(t), run)
	if err != nil {
		t.Fatal(err)
	}
	if !validPRJobs(jobs, builds) {
		t.Fatalf("run %s at %s: expected exactly the four successful quality jobs and builds %v, got %v", run.ID, run.HeadSHA, builds, jobs)
	}
	item, err := driver.GitHubRunArtifact(workContext(t), run, "ci-results-pr-quality")
	if err != nil {
		t.Fatal(err)
	}
	if !validPRQualityArtifact(item) {
		t.Fatalf("expected a small five-day quality artifact, got id=%d size=%d created=%v expires=%v",
			item.GetID(), item.GetSizeInBytes(), item.GetCreatedAt(), item.GetExpiresAt())
	}
	body, err := driver.GitHubArtifact(workContext(t), run, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPRQuality(body); err != nil {
		t.Fatalf("PR quality artifact %d: %v", item.GetID(), err)
	}
	t.Logf("run=%s quality artifact=%d digest=%s", run.ID, item.GetID(), item.GetDigest())
}

// The manifest reports unplanned targets as skipped. Check actual executions
// independently: SelfBuildJobs omits skipped jobs and binds the first attempt.
func validPRJobs(jobs []live.SelfBuildJob, builds []string) bool {
	want := map[string]bool{
		" / Setup: check pinned inputs": true,
		" / Select checks":              true,
		" / Nanolinter":                 true,
		" / PR check results":           true,
	}
	for _, build := range builds {
		want[build] = true
	}
	seen := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		name := job.Name
		// Reusable workflows prepend caller names; builds are top-level jobs.
		if i := strings.LastIndex(name, " / "); i >= 0 {
			name = name[i:]
		}
		if job.Status != "success" || job.ID <= 0 || seen[job.ID] || !want[name] {
			return false
		}
		seen[job.ID] = true
		delete(want, name)
	}

	return len(want) == 0
}

func validPRQualityArtifact(item *github.Artifact) bool {
	retention := item.GetExpiresAt().Sub(item.GetCreatedAt().Time)

	return item.GetID() > 0 && item.GetSizeInBytes() > 0 && item.GetSizeInBytes() <= 1<<20 &&
		!item.GetCreatedAt().IsZero() && retention >= 119*time.Hour && retention <= 121*time.Hour
}

func verifyPRQuality(body []byte) error {
	const member = "pr-quality-result.json"
	const limit = 16 << 10
	files, err := live.ReadArtifactZip(body, "", map[string]int64{member: limit}, limit)
	if err != nil {
		return err
	}
	var result struct {
		Version int               `json:"version"`
		Stage   string            `json:"stage"`
		Result  string            `json:"result"`
		Ran     bool              `json:"ran"`
		Targets map[string]string `json:"targets"`
	}
	if err := json.Unmarshal(files[member], &result); err != nil {
		return err
	}
	want := map[string]string{"nanolinter": "success", "megalinter": "skipped", "swift": "skipped"}
	if result.Version != 1 || result.Stage != "pr-quality" || !result.Ran || result.Result != "success" || !maps.Equal(result.Targets, want) {
		return live.ErrVerification
	}

	return nil
}

func TestOfflineGitHubPRQualityJobs(t *testing.T) {
	quality := []live.SelfBuildJob{
		{ID: 1, Name: "review / Setup: check pinned inputs / Setup: check pinned inputs", Status: "success"},
		{ID: 2, Name: "review / Select checks", Status: "success"},
		{ID: 3, Name: "review / lint / Nanolinter", Status: "success"},
		{ID: 4, Name: "review / PR check results", Status: "success"},
	}
	npm := []string{"Build npm"}
	mono := []string{"Build backend", "Build frontend"}
	build := live.SelfBuildJob{ID: 5, Name: "Build npm", Status: "success"}
	backend := live.SelfBuildJob{ID: 6, Name: "Build backend", Status: "success"}
	frontend := live.SelfBuildJob{ID: 7, Name: "Build frontend", Status: "success"}
	for _, tc := range []struct {
		name   string
		builds []string
		jobs   []live.SelfBuildJob
		valid  bool
	}{
		{"quality only", nil, quality, true},
		{"consumer", npm, append(quality, build), true},
		{"monorepo", mono, append(quality, frontend, backend), true},
		{"unexpected build", nil, append(quality, build), false},
		{"missing build", npm, quality, false},
		{"duplicate build", mono, append(quality, backend, live.SelfBuildJob{ID: 8, Name: backend.Name, Status: "success"}), false},
		{"nested build", npm, append(quality, live.SelfBuildJob{ID: 8, Name: "review / Build npm", Status: "success"}), false},
		{"swift", nil, append(quality, live.SelfBuildJob{ID: 8, Name: "pr / SwiftLint", Status: "success"}), false},
		{"mega", npm, append(quality, build, live.SelfBuildJob{ID: 8, Name: "review / MegaLinter", Status: "success"}), false},
		{"duplicate lint", nil, append(quality, live.SelfBuildJob{ID: 8, Name: "review / Nanolinter", Status: "success"}), false},
		{"cancelled results", nil, append(quality[:3:3], live.SelfBuildJob{ID: 4, Name: quality[3].Name, Status: "cancelled"}), false},
		{"duplicate ID", npm, append(quality, live.SelfBuildJob{ID: 1, Name: build.Name, Status: "success"}), false},
		{"failed build", npm, append(quality, live.SelfBuildJob{ID: 8, Name: build.Name, Status: "failure"}), false},
		{"missing setup", nil, quality[1:], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if validPRJobs(tc.jobs, tc.builds) != tc.valid {
				t.Fatalf("unexpected executed job verdict for %v", tc.jobs)
			}
		})
	}
}

func TestOfflineGitHubPRQuality(t *testing.T) {
	created := time.Unix(1700000000, 0)
	item := &github.Artifact{ID: new(int64(1)), SizeInBytes: new(int64(512)),
		CreatedAt: &github.Timestamp{Time: created}, ExpiresAt: &github.Timestamp{Time: created.Add(5 * 24 * time.Hour)}}
	if !validPRQualityArtifact(item) {
		t.Fatal("rejected five-day retention")
	}
	item.ExpiresAt.Time = created.Add(4 * 24 * time.Hour)
	if validPRQualityArtifact(item) {
		t.Fatal("accepted shortened retention")
	}

	const manifest = `{"version":1,"stage":"pr-quality","result":"success","ran":true,"targets":{"nanolinter":"success","megalinter":"skipped","swift":"skipped"}}`
	for name, data := range map[string]string{
		"valid":       manifest,
		"wrong stage": strings.Replace(manifest, "pr-quality", "build", 1),
		"failed lint": strings.Replace(manifest, `"nanolinter":"success"`, `"nanolinter":"failure"`, 1),
		"not run":     strings.Replace(manifest, "true", "false", 1),
		"truncated":   manifest[:len(manifest)-1],
		"oversized":   manifest + strings.Repeat(" ", 16<<10),
	} {
		t.Run(name, func(t *testing.T) {
			body := artifactZip(t, map[string][]byte{"pr-quality-result.json": []byte(data)}, "")
			if err := verifyPRQuality(body); (err == nil) != (name == "valid") {
				t.Fatalf("unexpected quality verdict: %v", err)
			}
		})
	}
}

func TestHosted_MacOSPullRequest(t *testing.T) {
	t.Run(liveCase(t, "github"), hostedMacOSPullRequest)
}

func githubHostedRunner(job *github.WorkflowJob, label string) bool {
	return label != "" && job.GetRunnerGroupName() == "GitHub Actions" && slices.Equal(job.Labels, []string{label})
}

func hostedMacOSPullRequest(t *testing.T) {
	if os.Getenv("FORGE_CI_E2E_HOSTED_MACOS") != "1" {
		t.Skip("set FORGE_CI_E2E_HOSTED_MACOS=1 to run the hosted macOS PR")
	}

	driver := openGitHubDriver(t)

	run := live.RunScenario(workContext(t), t, driver, live.Scenario{
		Label:      "gh-hosted-macos",
		FixtureDir: fixturePath(t, "go-cli"),
		Trigger: live.Trigger{
			Kind:       live.TriggerPR,
			Workflow:   "macos.yml",
			BaseBranch: "main",
			Branch:     "e2e-hosted-macos",
			Overlays: map[string]string{".github/workflows/macos.yml": `name: Hosted macOS
on: [pull_request]
permissions:
  contents: read
jobs:
  macos:
    runs-on: macos-15
    timeout-minutes: 10
    steps:
      - name: Verify hosted Darwin
        run: test "${{ runner.environment }}" = github-hosted && test "$(uname -s)" = Darwin && test "$(uname -m)" = arm64
      - name: Checkout macOS fixture
        uses: actions/checkout@df4cb1c069e1874edd31b4311f1884172cec0e10
        with:
          ref: ${{ github.event.pull_request.head.sha }}
          persist-credentials: false
      - name: Install macOS Go
        uses: actions/setup-go@4a3601121dd01d1626a1e23e37211e3254c1c06c
        with:
          go-version: '1.27.4'
          cache: false
      - name: Test macOS fixture
        env:
          PR_HEAD: ${{ github.event.pull_request.head.sha }}
        run: |
          test "$(git rev-parse HEAD)" = "$PR_HEAD"
          go test -count=1 ./...
`},
			Timeout: 30 * time.Minute,
		},
	})
	jobs, artifacts, err := driver.RunInventory(workContext(t), run)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].GetName() != "macos" || !githubHostedRunner(jobs[0], "macos-15") || len(artifacts) != 0 {
		t.Fatalf("expected one macos-15 job and no artifacts, got %d jobs, %d artifacts", len(jobs), len(artifacts))
	}
	requireHostedSteps(t, jobs[0], "Verify hosted Darwin", "Checkout macOS fixture", "Install macOS Go", "Test macOS fixture")
	t.Logf("macos-15 job %d tested PR head %s on Darwin arm64", jobs[0].GetID(), run.HeadSHA)
}

func requireHostedSteps(t *testing.T, job *github.WorkflowJob, expected ...string) {
	t.Helper()
	for _, step := range job.Steps {
		if len(expected) == 0 {
			break
		}
		if step.GetName() != expected[0] {
			continue
		}
		if step.GetStatus() != "completed" || step.GetConclusion() != "success" {
			t.Fatalf("job %d step %q did not succeed", job.GetID(), expected[0])
		}
		expected = expected[1:]
	}
	if len(expected) > 0 {
		t.Fatalf("job %d missing or out-of-order step %q", job.GetID(), expected[0])
	}
}
