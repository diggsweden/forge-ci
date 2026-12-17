// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestOfflineGoRecovery_CommitScope(t *testing.T) {
	const diff = "CHANGELOG.md\x00"
	for _, tc := range []struct {
		name, tag, changed, before, after string
		ok                                bool
	}{
		{"first", releaseTag, diff, "", "## [0.1.0]", true},
		{"patch", nextReleaseTag, diff, "v0.1.0", "v0.1.1\nv0.1.0", true},
		{"source change", releaseTag, diff + "main.go\x00", "", "v0.1.0", false},
		{"existing mention", nextReleaseTag, diff, "planned v0.1.1", "released v0.1.1", false},
		{"longer patch", nextReleaseTag, diff, "v0.1.0", "v0.1.10", false},
		{"build metadata", nextReleaseTag, diff, "v0.1.0", "v0.1.1+build", false},
	} {
		git := func(args ...string) string {
			switch args[0] {
			case "diff":
				return tc.changed
			case "ls-tree":
				return tc.before
			case "show":
				if args[1] == "final:CHANGELOG.md" {
					return tc.after
				}
				if args[1] == "head:CHANGELOG.md" && tc.before != "" {
					return tc.before
				}
			}
			t.Fatalf("%s: unexpected git arguments %q", tc.name, args)

			return ""
		}
		if problem := goRecoveryProblem(git, "head", "final", tc.tag); (problem == "") != tc.ok {
			t.Fatalf("%s: unexpected result %q", tc.name, problem)
		}
	}
}

func TestOfflineGoRecovery_PatchHandoff(t *testing.T) {
	run := live.RunResult{Repo: live.Repo{Name: "consumer"}}
	files := make(map[string][]byte)
	for path := range goBuildFiles(run) {
		files[path] = []byte("first build")
	}
	run.Release.TagName = nextReleaseTag
	if _, err := live.ReadArtifactZip(artifactZip(t, files, ""), "", goBuildFiles(run), 64<<20); err == nil {
		t.Fatal("patch accepted the interrupted build's SBOM bundle")
	}
	delete(files, "consumer-0.1.0-sboms.tar.gz")
	files["consumer-0.1.1-sboms.tar.gz"] = []byte("patch bundle")
	if _, err := live.ReadArtifactZip(artifactZip(t, files, ""), "", goBuildFiles(run), 64<<20); err != nil {
		t.Fatal(err)
	}
}
