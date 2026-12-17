// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"crypto/sha256"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestWebURLs_ResolveOnEveryForge(t *testing.T) {
	session, drivers := openLabDrivers(t)
	binary := buildLabCLI(t)
	client := &http.Client{Transport: session.HTTP().Transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, d := range drivers {
		ep := endpointOf(t, d)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			const tag = "v0.0.1"
			dir := t.TempDir()
			repo := live.NewScratchRepo(workContext(t), t, d, "web-links", live.RepoOpts{})
			notes := []byte("summary links\n")
			if err := os.WriteFile(filepath.Join(dir, "notes.md"), notes, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := d.PushTree(workContext(t), repo, dir, live.Trigger{Kind: live.TriggerTag, Tag: tag}); err != nil {
				t.Fatal(err)
			}
			trial := releaseTrial{d, repo, binary, dir}
			trial.run(t, "", "release", "publish", "--strategy", "reconcile", "--tag", tag, "--draft=false", "--release-notes-file", "notes.md", "--asset", "notes.md")
			trial.check(t, tag, map[string][32]byte{"notes.md": sha256.Sum256(notes)})
			slug := repo.Owner + "/" + repo.Name
			t.Run(liveCase(t, "links"), func(t *testing.T) {
				links := func(project, version string) map[string]string {
					t.Helper()

					return summaryLinks(t, binary, d.Name(), ep.WebBaseURL, project, version)
				}
				pages := links(slug, tag)
				for _, label := range []string{"Release", "Packages"} {
					checkPage(t, client, pages[label], true)
				}
				checkPage(t, client, links(slug, "v0.0.0-never-released")["Release"], false)
				checkPage(t, client, links(repo.Owner+"-missing/"+repo.Name, tag)["Packages"], false)
			})

			t.Run(liveCase(t, "attachment"), func(t *testing.T) {
				payload := []byte("supplemental\x00asset\n")
				if err := os.WriteFile(filepath.Join(dir, "extra.bin"), payload, 0o600); err != nil {
					t.Fatal(err)
				}
				trial.run(t, "", "release", "upload-attachments", "--tag", tag, "--pattern", "extra.bin")
				trial.check(t, tag, map[string][32]byte{"extra.bin": sha256.Sum256(payload), "notes.md": sha256.Sum256(notes)})
			})
		})
	}
}

func summaryLinks(t *testing.T, binary, forge, server, slug, tag string) map[string]string {
	t.Helper()
	// #nosec G702 -- the test selects the trusted executable; no shell is used.
	cmd := exec.CommandContext(workContext(t), binary, "report", "release", "--tag", tag, "--create-release-result", "success", "--repository", slug, "--server-url", server)
	cmd.Dir = t.TempDir()
	// Fix the summary sink independently of the provider that builds the URLs.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FORGE_CI_PROVIDER=" + forge, "GITLAB_CI=true"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("report: %v: %s", err, out)
	}
	links := map[string]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		label, raw, ok := strings.Cut(strings.TrimPrefix(line, "- ["), "](")
		if !ok || (label != "Packages" && label != "Release") {
			continue
		}
		raw = strings.TrimSuffix(raw, ")")
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Scheme+"://"+u.Host != strings.TrimRight(server, "/") || (links[label] != "" && links[label] != raw) {
			t.Fatalf("unexpected %s link", label)
		}
		links[label] = raw
	}
	if len(links) != 2 {
		t.Fatalf("missing release summary links: %s", out)
	}

	return links
}

func checkPage(t *testing.T, client *http.Client, link string, exists bool) {
	t.Helper()
	req, err := http.NewRequestWithContext(workContext(t), http.MethodGet, link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if exists && resp.StatusCode == http.StatusOK {
		return
	}
	if !exists && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusFound) {
		return
	}
	t.Fatalf("anonymous GET %s: %s (exists=%t)", link, resp.Status, exists)
}
