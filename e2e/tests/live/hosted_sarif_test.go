// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

const sarifReport = `{"version":"2.1.0","runs":[{
  "tool":{"driver":{"name":"forge-ci-live","rules":[{"id":"FCI-001","shortDescription":{"text":"Fixture finding"}}]}},
  "results":[{"ruleId":"FCI-001","level":"warning","message":{"text":"Fixture finding"},
    "locations":[{"physicalLocation":{"artifactLocation":{"uri":"fixture.txt"},"region":{"startLine":1}}}]}]
}]}`

func TestGitHubSecurity_SARIFUploadAPI(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		githubSARIFAPI(t, false)
	})
}

func TestGitHubSecurity_PrivateSARIFUploadAPI(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		if os.Getenv("FORGE_CI_E2E_GITHUB_PRIVATE_SCANS") != "1" {
			t.Skip("requires private GitHub Code Scanning on scratch repositories")
		}
		githubSARIFAPI(t, true)
	})
}

func githubSARIFAPI(t *testing.T, private bool) {
	t.Helper()
	driver := openGitHubDriver(t)
	binary := buildLabCLI(t)
	report := filepath.Join(t.TempDir(), "fixture.sarif")
	if err := os.WriteFile(report, []byte(sarifReport), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(workContext(t), 5*time.Minute)
	defer cancel()
	repo := live.NewScratchRepo(ctx, t, driver, "sarif-api", live.RepoOpts{Private: private})
	head, err := driver.PushTree(ctx, repo, t.TempDir(), live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{"fixture.txt": "fixture\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const ref = "refs/heads/main"
	if err = driver.UploadSARIF(ctx, repo, private, binary, report, head, ref, "accepted", false); err != nil {
		t.Fatalf("positive upload: %v", err)
	}
	if err = driver.UploadSARIF(ctx, repo, private, binary, report, head, ref, "denied", true); err != nil {
		t.Fatal(err)
	}
	analyses, alerts, err := driver.SARIFInventory(ctx, repo, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !exactSARIF(analyses, alerts, head, ref) {
		t.Fatalf("expected only the accepted analysis and its finding at %s; got %d analyses and %d alerts", head, len(analyses), len(alerts))
	}
	t.Logf("%s/%s id=%d commit=%s analysis=%d alert=%d", repo.Owner, repo.Name, repo.ID, head, analyses[0].GetID(), alerts[0].GetNumber())
}

func exactSARIF(analyses []*github.ScanningAnalysis, alerts []*github.Alert, head, ref string) bool {
	if len(analyses) != 1 || len(alerts) != 1 {
		return false
	}
	a, alert := analyses[0], alerts[0]
	instance := alert.GetMostRecentInstance()

	return a.GetCommitSHA() == head && a.GetRef() == ref && a.GetError() == "" && a.GetCategory() == "accepted" &&
		a.GetTool().GetName() == "forge-ci-live" && a.GetResultsCount() == 1 &&
		alert.GetRule().GetID() == "FCI-001" && instance.GetLocation().GetPath() == "fixture.txt" &&
		instance.GetCommitSHA() == head && instance.GetRef() == ref && instance.GetCategory() == "accepted"
}

func TestOfflineGitHubSARIFInventory(t *testing.T) {
	var analyses []*github.ScanningAnalysis
	var alerts []*github.Alert
	if err := json.Unmarshal([]byte(`[{"commit_sha":"head","ref":"main","category":"accepted","tool":{"name":"forge-ci-live"},"results_count":1}]`), &analyses); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[{"rule":{"id":"FCI-001"},"most_recent_instance":{"ref":"main","category":"accepted","commit_sha":"head","location":{"path":"fixture.txt"}}}]`), &alerts); err != nil {
		t.Fatal(err)
	}
	if !exactSARIF(analyses, alerts, "head", "main") {
		t.Fatal("expected the fixture finding")
	}
	denied := "denied"
	other := &github.ScanningAnalysis{Category: &denied}
	if exactSARIF([]*github.ScanningAnalysis{analyses[0], other}, alerts, "head", "main") {
		t.Fatal("accepted a write from the denied upload")
	}
	stale := "old"
	alerts[0].MostRecentInstance.CommitSHA = &stale
	if exactSARIF(analyses, alerts, "head", "main") {
		t.Fatal("accepted a stale alert alongside a current analysis")
	}
}
