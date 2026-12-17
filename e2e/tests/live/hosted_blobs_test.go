// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

func TestGitHubArtifact_SharedBlobs(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		d := openGitHubDriver(t)
		engine, sha := requiredEnv(t, "LAYER_REPO"), requiredEnv(t, "ENGINE_REF")
		if !regexp.MustCompile(`^[\w.-]+/[\w.-]+$`).MatchString(engine) || !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(sha) {
			t.Fatal("expected a published owner/repository and full commit SHA")
		}
		source := os.Getenv("FORGE_CI_TEST_SOURCE")
		if !filepath.IsAbs(source) {
			t.Fatal("set FORGE_CI_TEST_SOURCE to an absolute checkout path")
		}
		files := map[string]string{}
		for _, name := range []string{"action.yml", "index.cjs"} {
			files["upload-blob-store/"+name] = string(readFixtureBytes(t, filepath.Join(source, ".github/actions/upload-blob-store", name)))
		}
		body := readFixtureBytes(t, filepath.Join(fixturePath(t, "github-blobs"), "workflow.yml.tmpl"))
		files[".github/workflows/blobs.yml"] = strings.NewReplacer("@ENGINE@", engine, "@SHA@", sha, "@IMAGE@", pinnedImage(t, "RUNTIME_IMAGE")).Replace(string(body))
		for _, job := range blobJobs() {
			for path, data := range blobFiles(job) {
				files["data/"+job+"/"+path] = data
			}
		}
		ctx := workContext(t)
		run := live.RunScenario(ctx, t, d, live.Scenario{
			Label: "blobs", FixtureDir: t.TempDir(),
			Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "blobs.yml", Overlays: files, Timeout: 30 * time.Minute},
		})
		jobs, artifacts, err := d.RunInventory(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		items, err := blobInventory(jobs, artifacts)
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range blobJobs() {
			archive, err := d.GitHubArtifact(ctx, run, items["readback-"+job])
			if err != nil {
				t.Fatal(err)
			}
			id := items["layout-"+job].GetID()
			if err := checkBlobReadback(archive, job, id); err != nil {
				t.Fatalf("%s: %v", job, err)
			}
			t.Logf("%s layout=%d readback=%d", job, id, items["readback-"+job].GetID())
		}
	})
}

func blobJobs() []string { return []string{"seed", "reuse", "race-a", "race-b"} }

func blobPayload(job string) string {
	group := "sequential"
	if strings.HasPrefix(job, "race-") {
		group = "concurrent"
	}
	line := "shared " + group + " blob\x00\xff\n"

	return strings.Repeat(line, (1<<20)/len(line)+1)
}

func blobFiles(job string) map[string]string {
	data := blobPayload(job)

	return map[string]string{
		"blobs/sha256/" + reviewHash([]byte(data)): data,
		".hidden": "hidden\n", "nested/path with space": job + "\n",
	}
}

func blobName(job string) string {
	return "blob-" + reviewHash([]byte(blobPayload(job))) + "-" + reviewHash([]byte("layout-" + job))[:16]
}

func blobInventory(jobs []*github.WorkflowJob, artifacts []*github.Artifact) (map[string]*github.Artifact, error) {
	names := make(map[string]int64)
	seen := make(map[int64]bool)
	for _, job := range jobs {
		if job.GetID() <= 0 || seen[job.GetID()] || names[job.GetName()] != 0 {
			return nil, live.ErrVerification
		}
		seen[job.GetID()] = true
		names[job.GetName()] = job.GetID()
	}
	items := make(map[string]*github.Artifact)
	ids := make(map[int64]bool)
	for _, item := range artifacts {
		name, id := item.GetName(), item.GetID()
		age := item.GetExpiresAt().Sub(item.GetCreatedAt().Time)
		if id <= 0 || ids[id] || items[name] != nil || item.GetExpired() || item.GetSizeInBytes() <= 0 ||
			item.GetSizeInBytes() > 1<<20 || item.GetCreatedAt().IsZero() || age < 23*time.Hour || age > 25*time.Hour {
			return nil, fmt.Errorf("unexpected artifact %q id=%d retention=%s: %w", name, id, age, live.ErrVerification)
		}
		items[name], ids[id] = item, true
	}
	for _, job := range blobJobs() {
		if names[job] == 0 || items["layout-"+job] == nil || items["readback-"+job] == nil {
			return nil, fmt.Errorf("incomplete job %s: %w", job, live.ErrVerification)
		}
	}
	// Sequential reuse must keep the seed. Concurrent writers can each
	// have uploaded a copy before learning of the other writer.
	copies := 0
	for _, job := range []string{"race-a", "race-b"} {
		if items[blobName(job)] != nil {
			copies++
		}
	}
	if len(jobs) != 4 || items[blobName("seed")] == nil || copies == 0 || len(items) != 2*len(jobs)+1+copies {
		return nil, fmt.Errorf("unexpected shared blob inventory (%d jobs, %d artifacts, %d concurrent copies): %w", len(jobs), len(items), copies, live.ErrVerification)
	}

	return items, nil
}

func checkBlobReadback(archive []byte, job string, id int64) error {
	identity := strconv.FormatInt(id, 10) + "\n"
	want := map[string]string{"before": identity, "after": identity}
	for path, data := range blobFiles(job) {
		want["restored/"+path] = data
	}
	limits := make(map[string]int64)
	for path, data := range want {
		limits[path] = int64(len(data))
	}
	got, err := live.ReadArtifactZip(archive, "", limits, 2<<20)
	if err != nil {
		return err
	}
	for path, data := range want {
		if string(got[path]) != data {
			return fmt.Errorf("changed %s: %w", path, live.ErrVerification)
		}
	}

	return nil
}

func TestOfflineGitHubSharedBlobs(t *testing.T) {
	now := time.Now()
	jobs := make([]*github.WorkflowJob, 0, len(blobJobs()))
	var items []*github.Artifact
	add := func(name string) {
		items = append(items, &github.Artifact{
			Name: &name, ID: new(int64(len(items) + 1)), SizeInBytes: new(int64(512)),
			CreatedAt: &github.Timestamp{Time: now}, ExpiresAt: &github.Timestamp{Time: now.Add(24 * time.Hour)},
		})
	}
	for i, job := range blobJobs() {
		jobs = append(jobs, &github.WorkflowJob{Name: &job, ID: new(int64(i + 1))})
		add("layout-" + job)
		add("readback-" + job)
	}
	add(blobName("seed"))
	add(blobName("race-a"))
	if _, err := blobInventory(jobs, items); err != nil {
		t.Fatal(err)
	}
	add(blobName("race-b"))
	if _, err := blobInventory(jobs, items); err != nil {
		t.Fatal(err)
	}
	add(blobName("reuse"))
	if _, err := blobInventory(jobs, items); err == nil {
		t.Fatal("accepted a second sequential copy")
	}
	items[0].ExpiresAt.Time = now.Add(7 * 24 * time.Hour)
	if _, err := blobInventory(jobs, items[:10]); err == nil {
		t.Fatal("accepted default retention")
	}
	files := map[string][]byte{"before": []byte("11\n"), "after": []byte("11\n")}
	for path, data := range blobFiles("seed") {
		files["restored/"+path] = []byte(data)
	}
	if err := checkBlobReadback(artifactZip(t, files, ""), "seed", 11); err != nil {
		t.Fatal(err)
	}
	files["after"] = []byte("12\n")
	if err := checkBlobReadback(artifactZip(t, files, ""), "seed", 11); err == nil {
		t.Fatal("accepted identical bytes from a replacement layout")
	}
	files["after"] = files["before"]
	delete(files, "restored/.hidden")
	if err := checkBlobReadback(artifactZip(t, files, ""), "seed", 11); err == nil {
		t.Fatal("accepted an incomplete restore")
	}
}
