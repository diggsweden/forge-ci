// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestOfflineNPMRecovery_Approval(t *testing.T) {
	in := releaseInputs{kind: "npm", releaseOptions: releaseOptions{external: true, npmRecovery: true}}
	if in.provisionKind() != npmPrepare {
		t.Fatal("first request must use preparation-only provisioning")
	}
	in.npmRecovery = false
	if in.provisionKind() != "external-npm" {
		t.Fatal("changed ordinary npm provisioning")
	}
	sha := strings.Repeat("a", 40)
	ok := []byte("approved external-npm-recovery 42 " + sha + "\n")
	if !approvedNPMStage(ok, npmRecover, 42, sha) || approvedNPMStage(nil, npmRecover, 42, sha) ||
		approvedNPMStage(ok, npmPrepare, 42, sha) || approvedNPMStage(ok, npmRecover, 41, sha) ||
		approvedNPMStage(ok, npmRecover, 42, strings.Repeat("b", 40)) {
		t.Fatal("approval must bind the grant, scratch ID and staged commit")
	}
}

func TestOfflineNPMRecovery_Checkpoint(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	image := "lab.invalid/npm@sha256:" + strings.Repeat("a", 64)
	t.Setenv("FORGE_CI_E2E_NPM_IMAGE", image)
	in := releaseInputs{kind: "npm", image: image, layer: live.PublishedLayer{SHA: "HEAD", OwnerRepo: "lab/engine"}}
	const caller = ".forgejo/workflows/release-workflow.yml"
	files := map[string]string{caller: in.forgejo(t, nil)}
	addReleaseCheckpoint(t, files, live.AfterNPMBuild)
	var workflow struct {
		Jobs map[string]struct {
			Needs     yaml.Node `yaml:"needs"`
			If        string    `yaml:"if"`
			Container struct {
				Image string `yaml:"image"`
			} `yaml:"container"`
		} `yaml:"jobs"`
	}
	if err = yaml.Unmarshal([]byte(files[caller]), &workflow); err != nil {
		t.Fatal(err)
	}
	hold, publish := workflow.Jobs["release-checkpoint"], workflow.Jobs["sign-and-publish"]
	var needs []string
	if hold.Needs.Value != "build" || hold.Container.Image != image || publish.Needs.Decode(&needs) != nil ||
		!slices.Equal(needs, []string{"prepare", "build", "release-checkpoint"}) ||
		!strings.Contains(publish.If, "needs.release-checkpoint.result == 'success'") {
		t.Fatal("npm signing must wait for the post-build hold")
	}
}

func TestOfflineNPMRecovery_Inventory(t *testing.T) {
	repo := live.Repo{ID: 7}
	names := []string{"one", "two"}
	before := live.PackageInventory{1: {ID: 1, Name: "old", Type: "npm", Version: "1.0.0"}}
	after := maps.Clone(before)
	for id, name := range names {
		key := int64(id + 2)
		row := after[key]
		row.ID, row.Name, row.Type, row.Version, row.Repository.ID = key, name, "npm", "0.1.1", repo.ID
		after[key] = row
	}
	inventory := externalInventory{before: before, after: after, tag: nextReleaseTag}
	if err := inventory.verify(repo, names, live.NPMPackages); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []string{"interrupted", "missing", "foreign", "duplicate", "removed"} {
		inventory.after = maps.Clone(after)
		row := after[3]
		switch issue {
		case "interrupted":
			row.ID, row.Version = 4, "0.1.0"
			inventory.after[4] = row
		case "missing":
			delete(inventory.after, 3)
		case "foreign":
			row.Repository.ID++
			inventory.after[3] = row
		case "duplicate":
			row.ID = 4
			inventory.after[4] = row
		case "removed":
			delete(inventory.after, 1)
		}
		if inventory.verify(repo, names, live.NPMPackages) == nil {
			t.Fatalf("accepted %s package", issue)
		}
	}
}

func TestOfflineNPMRecovery_PatchScope(t *testing.T) {
	dirs := map[string]string{"app": "web"}
	const diff = "CHANGELOG.md\x00web/package.json\x00web/package-lock.json\x00"
	const lock = `{"version":"0.1.1"}`
	for _, tc := range []struct {
		name, changes, log, locked string
		wantOK                     bool
	}{
		{"patch", diff, "v0.1.1", lock, true},
		{"prerelease", diff, "v0.1.1-rc.1", lock, false},
		{"extra", diff + "web/script.js\x00", "v0.1.1", lock, false},
		{"missing_lock", strings.TrimSuffix(diff, "web/package-lock.json\x00"), "v0.1.1", lock, false},
		{"stale_lock", diff, "v0.1.1", `{"version":"0.1.0"}`, false},
	} {
		git := func(args ...string) string {
			if args[0] == "diff" {
				return tc.changes
			}

			return map[string]string{
				"head:CHANGELOG.md": "v0.1.0", "patch:CHANGELOG.md": tc.log,
				"web/package-lock.json": "exists", "patch:web/package-lock.json": tc.locked,
				"patch:web/package.json": `{"name":"app","version":"0.1.1"}`,
			}[args[len(args)-1]]
		}
		if problem := npmPatchProblem(git, dirs, "head", "patch"); (problem == "") != tc.wantOK {
			t.Fatalf("%s: unexpected result %q", tc.name, problem)
		}
	}
}
