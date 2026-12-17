// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestSnapshotImages_NPMFileOnly plans a dependency-free npm library without
// images. build-files must refuse a stale pack, then keep the original versioned
// package alone beside its unsigned, source-bound snapshot receipt.
func TestSnapshotImages_NPMFileOnly(t *testing.T) {
	t.Parallel()
	lockToolchains(t, "npm")

	requireTool(t, "npm")
	repo := initGitRepo(t, nil, nil)
	pkg := filepath.Join(repo, "lib")
	for _, name := range []string{"package.json", "package-lock.json"} {
		writeHandoffFile(t, filepath.Join(pkg, name), readFile(t, filepath.Join(fixture("npm-lib"), name)))
	}
	const cli = "console.log('snapshot fixture');\n"
	writeHandoffFile(t, filepath.Join(pkg, "dist/cli.js"), cli)
	writeHandoffFile(t, filepath.Join(pkg, ".npmrc"), "offline=true\naudit=false\nfund=false\nupdate-notifier=false\n")
	writeHandoffFile(t, filepath.Join(repo, ".forge-ci/artifacts.yml"), `artifacts:
  - name: library
    project-type: npm
    working-directory: lib
    sboms: none
`)
	gitAt(t, repo, "add", ".")
	gitAt(t, repo, "commit", "-qm", "declare npm library")
	head := gitAt(t, repo, "rev-parse", "HEAD")
	opts := runOpts{dir: repo}
	_, stderr, code := run(t, opts, "container", "snapshot-images", "plan", "--publish-files",
		"--branch", "snapshot-check", "--source-sha", head, "--output", "plan.json")
	if code != 0 {
		t.Fatalf("plan exit=%d: %s", code, stderr)
	}
	var plan struct {
		SourceSHA                 string `json:"source_sha"`
		SourceBranch              string `json:"source_branch"`
		Enabled                   *bool
		Images, Builds, Artifacts []json.RawMessage
		Files                     []struct {
			Name             string
			ProjectType      string `json:"project_type"`
			WorkingDirectory string `json:"working_directory"`
		}
	}
	decodeJSON(t, "plan", readFile(t, filepath.Join(repo, "plan.json")), &plan)
	if plan.SourceSHA != head || plan.SourceBranch != "snapshot-check" || plan.Enabled == nil || *plan.Enabled ||
		len(plan.Images)+len(plan.Builds)+len(plan.Artifacts) != 0 ||
		len(plan.Files) != 1 || plan.Files[0].Name != "library" || plan.Files[0].ProjectType != "npm" || plan.Files[0].WorkingDirectory != "lib" {
		t.Fatalf("want only the library file output, got %+v", plan)
	}

	const tarball = "fixture-npm-lib-0.1.0.tgz"
	packed := filepath.Join(pkg, tarball)
	output := filepath.Join(repo, "snapshot-files")
	build := func() (string, string, int) {
		return run(t, opts, "container", "snapshot-images", "build-files", "--image-plan", "plan.json", "--name", "library")
	}
	writeHandoffFile(t, packed, "stale")
	if _, stderr, code = build(); code != 70 || !strings.Contains(stderr, "snapshot npm producer refuses preexisting tarballs") {
		t.Fatalf("stale pack: exit=%d stderr=%s", code, stderr)
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) || readFile(t, packed) != "stale" {
		t.Fatalf("refusal must leave the stale pack untouched and no output (lstat: %v)", err)
	}
	if err := os.Remove(packed); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code = build(); code != 0 {
		t.Fatalf("build-files exit=%d: %s", code, stderr)
	}
	bundle := filepath.Join(output, "library")
	kept := filepath.Join(bundle, tarball)
	if readFile(t, kept) != readFile(t, packed) {
		t.Fatal("snapshot did not keep the original npm pack bytes")
	}
	files, entries := readTarGz(t, kept)
	want := map[string]string{
		"package/package.json": readFile(t, filepath.Join(fixture("npm-lib"), "package.json")),
		"package/dist/cli.js":  cli,
	}
	if entries != len(want) || !maps.Equal(files, want) {
		t.Fatalf("unexpected npm pack (%d entries): %v", entries, files)
	}
	checkNPMFilesReceipt(t, output, head, tarball)
}

func checkNPMFilesReceipt(t *testing.T, output, head, tarball string) {
	t.Helper()
	bundle := filepath.Join(output, "library")
	for dir, names := range map[string][]string{output: {"library"}, bundle: {tarball, "snapshot-files.json"}} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != len(names) {
			t.Fatalf("read %s: got %v, want %v (err=%v)", dir, entries, names, err)
		}
		for i, entry := range entries {
			if entry.Name() != names[i] || entry.IsDir() != (dir == output) || entry.Type()&os.ModeSymlink != 0 {
				t.Fatalf("unexpected snapshot entry in %s: %v", dir, entry)
			}
		}
	}
	kept := filepath.Join(bundle, tarball)
	expected := fmt.Sprintf(`{
		"version":1,"source_sha":%q,"source_branch":"snapshot-check",
		"snapshot_version":"0.0.0-snapshot-snapshot-check-%s",
		"name":"library","project_type":"npm","signing":"NONE",
		"files":[{"path":%q,"sha256":%q,"size":%d,"mode":"0644"}]
	}`, head, head[:7], tarball, sha256File(t, kept), len(readFile(t, kept)))
	var got, want map[string]any
	decodeJSON(t, "receipt", readFile(t, filepath.Join(bundle, "snapshot-files.json")), &got)
	decodeJSON(t, "expected receipt", expected, &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("receipt = %v, want %v", got, want)
	}
}
