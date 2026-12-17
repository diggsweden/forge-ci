// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"path/filepath"
	"strings"
	"testing"
)

// A manifest in a meta project is not permission to bump it. Exercise both
// prepare and the publisher's independent check of the tagged Git history.
func TestMetaRelease_ChangelogOnly(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		changeManifest bool
		mergeRelease   bool
		moveRequest    bool
		wantRefusal    string
	}{
		{name: "changelog"},
		{name: "extra_parent", mergeRelease: true, wantRefusal: "is not the single child of the authorised source"},
		{name: "unplanned_manifest_bump", changeManifest: true, wantRefusal: "must change only CHANGELOG.md"},
		{name: "remote_request_moved", moveRequest: true, wantRefusal: "local release request object does not match remote object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initGitRepo(t, nil, nil)
			git := func(args ...string) string {
				t.Helper()

				return gitAt(t, repo, args...)
			}
			manifest := filepath.Join(repo, "package.json")
			changelog := filepath.Join(repo, "CHANGELOG.md")
			writeHandoffFile(t, filepath.Join(repo, ".forge-ci", "artifacts.yml"), "artifacts:\n  - name: scripts\n    project-type: meta\n")
			writeHandoffFile(t, manifest, `{"name":"scripts","version":"0.0.0"}`)
			writeHandoffFile(t, changelog, "# Changelog\n")
			git("add", ".")
			git("commit", "-qm", "seed")
			git("tag", "release-request/v1.2.3")
			request := git("rev-parse", "HEAD")

			work := t.TempDir()
			plan, matrix := filepath.Join(work, "prepare.json"), filepath.Join(work, "versions.json")
			paths := filepath.Join(work, "paths")
			opts := runOpts{dir: repo}
			if _, stderr, code := run(t, opts, "plan", "release-versions", "--matrix-output", matrix, "--prepare-plan-output", plan); code != 0 {
				t.Fatalf("plan versions: %s", stderr)
			}
			if got := strings.TrimSpace(readFile(t, matrix)); got != "[]" {
				t.Fatalf("expected no toolchain jobs, got %s", got)
			}
			_, stderr, code := run(t, opts, "version", "bump-plan", "--version", "1.2.3",
				"--prepare-stage-plan-json", readFile(t, plan), "--paths-file", paths)
			if code != 0 || !strings.Contains(stderr, "Meta project type - no version file to update") {
				t.Fatalf("expected explicit meta bump, exit %d: %s", code, stderr)
			}
			if got := readFile(t, paths); got != "" {
				t.Fatalf("unexpected bump paths: %q", got)
			}
			if got := git("status", "--porcelain"); got != "" {
				t.Fatalf("meta bump changed checkout: %s", got)
			}

			writeHandoffFile(t, changelog, "# Changelog\n\n## v1.2.3\n")
			if tc.changeManifest {
				writeHandoffFile(t, manifest, `{"name":"scripts","version":"1.2.3"}`)
			}
			const subject = "chore(release): bump to v1.2.3"
			if tc.mergeRelease {
				// Keep the allowed diff and the request as first parent. A
				// first-parent-only check would accept this extra history.
				side := git("commit-tree", "HEAD^{tree}", "-m", "unrelated history")
				git("add", "CHANGELOG.md")
				merge := git("commit-tree", git("write-tree"), "-p", request, "-p", side, "-m", subject)
				git("reset", "--soft", merge)
			} else {
				git("commit", "-qam", subject)
			}
			git("tag", "-a", "v1.2.3", "-m", "release")
			remote := filepath.Join(work, "remote.git")
			git("clone", "--bare", ".", remote)
			git("remote", "add", "origin", remote)
			if tc.moveRequest {
				// Leave the checkout at the original request binding.
				gitAt(t, remote, "update-ref", "refs/tags/release-request/v1.2.3", git("rev-parse", "HEAD"), request)
			}
			if _, stderr, code = run(t, opts, "plan", "release-versions", "--prepare-plan-output", plan); code != 0 {
				t.Fatalf("publisher plan: %s", stderr)
			}
			_, stderr, code = run(t, opts, "validate", "release", "tag", "--tag", "v1.2.3",
				"--release-sha", git("rev-parse", "HEAD"), "--expected-parent", request,
				"--changelog-only", "--prepare-plan-file", plan)
			if tc.wantRefusal != "" {
				if code != exitValidation || !strings.Contains(stderr, tc.wantRefusal) {
					t.Fatalf("expected %q, exit %d: %s", tc.wantRefusal, code, stderr)
				}
				if tc.changeManifest {
					assertContains(t, "stderr", stderr, "package.json")
				}
			} else if code != 0 {
				t.Fatalf("changelog-only release rejected: %s", stderr)
			}
		})
	}
}
