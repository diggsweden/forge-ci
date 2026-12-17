// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func verifyGoCommands(t *testing.T, driver live.ForgeDriver, repo live.Repo, dir string, freshModule bool) {
	t.Helper()
	module := "example.invalid/e2e-go-cli"
	if freshModule {
		module = goModulePath(t, driver, repo)
	}
	assets := []string{"e2e-go-cli"}
	if driver.Name() == "forgejo" {
		assets = []string{"e2e-go-cli-linux-amd64", "e2e-go-cli-linux-arm64"}
	}
	for _, asset := range assets {
		info, err := buildinfo.ReadFile(filepath.Join(dir, asset))
		if err != nil {
			t.Fatalf("read published Go build info for %s: %v", asset, err)
		}
		if info.Path != module {
			t.Fatalf("%s: got Go command %q, want %q", asset, info.Path, module)
		}
	}
}

func verifyGitLabFiles(ctx context.Context, t *testing.T, gl *live.GitLabDriver, result live.RunResult, buildID int64, payloadDir, asset string) {
	t.Helper()
	const sbom = "build.cdx.json"
	bundle := result.Repo.Name + "-" + strings.TrimPrefix(result.Release.TagName, "v") + "-sboms.tar.gz"
	verifyFileInventory(ctx, t, result.Release, payloadDir, asset, bundle)

	compare := func(name string, published []byte) {
		t.Helper()
		data, err := gl.ReleaseBuildFile(ctx, result.Repo, buildID, name)
		if err != nil {
			t.Fatalf("read build %d dist/%s: %v", buildID, name, err)
		}
		if len(data) == 0 || !bytes.Equal(data, published) {
			t.Fatalf("published bytes differ from build %d dist/%s", buildID, name)
		}
	}
	compare("bin/"+asset, readFixtureBytes(t, filepath.Join(payloadDir, asset)))

	archive := readFixtureBytes(t, filepath.Join(payloadDir, bundle))
	compare(bundle, archive)
	document, err := archivedFile(archive, sbom, 1<<20)
	if err != nil {
		t.Fatalf("expected only %s in %s: %v", sbom, bundle, err)
	}
	compare(sbom, document)
	var bom struct {
		Format      string `json:"bomFormat"`
		SpecVersion string `json:"specVersion"`
		Version     int    `json:"version"`
	}
	if json.Unmarshal(document, &bom) != nil || bom.Format != "CycloneDX" || bom.SpecVersion == "" || bom.Version < 1 {
		t.Fatalf("invalid CycloneDX document in %s", bundle)
	}
}

func verifyFileInventory(ctx context.Context, t *testing.T, rel live.Release, dir, asset, bundle string) {
	t.Helper()
	// verifySignedRelease saved only the four statement files and the subjects
	// common to both signed statements. Check these before adding signatures.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	want := append(signedAssets(), asset, bundle)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("verified release files: got %q, want %q", got, want)
	}

	verifyFileSignatures(ctx, t, rel, dir, []string{asset, bundle})
}

func verifyFileSignatures(ctx context.Context, t *testing.T, rel live.Release, dir string, subjects []string) {
	t.Helper()
	assets := make(map[string]live.ReleaseAsset)
	for _, asset := range rel.Assets {
		assets[asset.Name] = asset
	}
	want := signedAssets()
	for _, name := range subjects {
		want = append(want, name, name+".sigstore.json")
	}
	if len(rel.Assets) != len(want) {
		t.Fatalf("got %d release assets, want %d", len(rel.Assets), len(want))
	}
	for _, name := range want {
		if _, ok := assets[name]; !ok {
			t.Fatalf("missing release asset %s", name)
		}
	}
	for _, name := range subjects {
		signature, err := live.DownloadReleaseAsset(ctx, suite.session.HTTP(), assets[name+".sigstore.json"], dir)
		if err != nil {
			t.Fatalf("download signature for %s: %v", name, err)
		}
		if err := live.VerifyCosignBlob(ctx, filepath.Join(dir, name), signature, requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")); err != nil {
			t.Fatalf("verify %s: %v", name, err)
		}
	}
}
