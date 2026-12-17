// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestRelease_ContainerBuildah(t *testing.T) {
	test := releaseCase{label: "ctr-buildah", fixture: "release-service", kind: "container", forge: "forgejo", verify: verifyContainer}
	// A default or mixed selection must not dispatch privileged consumer jobs.
	if os.Getenv("LAB_ENDPOINTS") == "gitlab" {
		test.forge = "gitlab"
		test.options.buildah = &gitlabBuildahRelease{}
	}
	runRelease(t, test)
}

func TestRelease_ContainerKaniko(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, _ string) {
		t.Helper()
		test := releaseCase{label: "ctr-kaniko", fixture: "release-service", kind: "container", verify: verifyContainer}
		runConsumerRelease(t, gl, test, live.RepoOpts{})
	})
}

func TestOfflineReleaseImageHandoff(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	if _, err := exec.LookPath("cyclonedx-gomod"); err != nil {
		t.Skip("requires cyclonedx-gomod")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixturePath(t, "release-service"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cli, filepath.Join(dir, "forge-ci")); err != nil {
		t.Fatal(err)
	}
	overlays, err := live.RenderWorkflowOverlays(live.WorkflowSpec{
		Forge: "gitlab", LayerRepo: "lab/layer", EngineRef: "HEAD", ProjectType: "container", ArtifactName: "e2e-release-service",
	})
	if err != nil {
		t.Fatal(err)
	}
	const declaration = ".forge-ci/artifacts.yml"
	if err = os.WriteFile(filepath.Join(dir, declaration), []byte(overlays[declaration]), 0o600); err != nil {
		t.Fatal(err)
	}
	const asset = "e2e-release-service-linux-amd64"
	head := strings.Repeat("a", 40)
	for _, family := range []string{"go", ""} {
		cmd := exec.CommandContext(workContext(t), "bash", ".forge-ci/build-release.sh")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GOWORK=off", "GOPROXY=off",
			"FORGE_CI_BUILD_FAMILY=" + family, "RELEASE_SHA=" + head, "RELEASE_TAG=" + releaseTag, "CI_PROJECT_NAME=release-service"}
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("family %q: %v: %s", family, runErr, out)
		}
	}
	// #nosec G702 -- operator-supplied test binary with fixed arguments.
	validate := exec.CommandContext(workContext(t), cli, "release", "files", "validate", "--unsigned",
		"--artifacts-config", declaration, "--manifest", "dist/release-files.json", "--dist-dir", "dist")
	validate.Dir = dir
	if out, runErr := validate.CombinedOutput(); runErr != nil {
		t.Fatalf("release files: %v: %s", runErr, out)
	}
	data := readFixtureBytes(t, filepath.Join(dir, "image-context", "dist", "linux-amd64", asset))
	checkReleaseCopy(t, filepath.Join(dir, "dist", "linux-amd64"), asset, data)
	if sums := readFixtureBytes(t, filepath.Join(dir, "dist", "checksums.sha256")); !strings.Contains(string(sums), reviewHash(data)+"  "+asset+"\n") {
		t.Fatal("declared checksum does not match the image context")
	}
	img := scratchFixtureImage(t, map[string][]byte{"service": data}, head, "0.1.0")
	if _, err = verifiedImageLabels(img, "amd64", head); err != nil {
		t.Fatal(err)
	}
	if _, err = verifiedImageLabels(img, "amd64", strings.Repeat("b", 40)); err == nil {
		t.Fatal("accepted a different release revision")
	}
	if _, err = verifiedImageLabels(img, "arm64", head); err == nil {
		t.Fatal("accepted a platform different from the image config")
	}
	if err = checkServiceImage(img, data, elf.EM_X86_64); err != nil {
		t.Fatal(err)
	}
	if checkServiceImage(img, data, elf.EM_AARCH64) == nil || checkServiceImage(img, append(data, 0), elf.EM_X86_64) == nil {
		t.Fatal("accepted wrong architecture or changed release bytes")
	}
	for _, entries := range []map[string][]byte{nil, {"bin/service": data}} {
		if checkServiceImage(scratchFixtureImage(t, entries, head, "0.1.0"), data, elf.EM_X86_64) == nil {
			t.Fatal("accepted image without /service")
		}
	}
}

func checkReleaseCopy(t *testing.T, dir, asset string, data []byte) {
	t.Helper()
	if len(data) == 0 || !bytes.Equal(data, readFixtureBytes(t, filepath.Join(dir, asset))) {
		t.Fatalf("build handoff differs from signed asset %s", asset)
	}
}

func verifyContainer(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, dir string) {
	t.Helper()
	repo := run.Repo
	path := repo.Owner + "/" + repo.Name
	if d.Name() == "gitlab" {
		path = repo.PublicationProject + "/" + repo.Name
	}
	tag, err := name.NewTag(registryHost(t, d)+"/"+path+":"+releaseTag, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := remote.Get(tag, registryOptions(ctx)...)
	if err != nil {
		t.Fatal(err)
	}
	digest := tag.Context().Digest(desc.Digest.String()).String()
	platforms := map[string]elf.Machine{"amd64": elf.EM_X86_64}
	if fj, ok := d.(*live.ForgejoDriver); ok {
		platforms["arm64"] = elf.EM_AARCH64
		body, zipErr := fj.RunArtifactZip(ctx, run, "image-context", 64<<20)
		if zipErr != nil {
			t.Fatal(zipErr)
		}
		want := map[string]int64{}
		for arch := range platforms {
			want["dist/linux-"+arch+"/e2e-release-service-linux-"+arch] = 32 << 20
		}
		files, zipErr := live.ReadArtifactZip(body, "", want, 64<<20)
		if zipErr != nil {
			t.Fatal(zipErr)
		}
		for file, data := range files {
			checkReleaseCopy(t, dir, filepath.Base(file), data)
		}
	}
	index, err := desc.ImageIndex()
	if err != nil {
		t.Fatal(err)
	}
	checkReleasePlatforms(t, index, platforms, dir, run.Release.Commit)
	key := requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")
	statement := verifyImageEvidence(ctx, t, digest, key)
	checkSource(t, statement, releaseSource(t, d, run), releaseTag, run.Release.Commit)
}

func checkReleasePlatforms(t *testing.T, index v1.ImageIndex, platforms map[string]elf.Machine, dir, commit string) {
	t.Helper()
	manifest, err := index.IndexManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range manifest.Manifests {
		p := entry.Platform
		if p == nil || p.OS != "linux" || platforms[p.Architecture] == 0 {
			t.Fatalf("unexpected or duplicate release platform: %v", p)
		}
		data := readFixtureBytes(t, filepath.Join(dir, "e2e-release-service-linux-"+p.Architecture))
		img, err := index.Image(entry.Digest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = verifiedImageLabels(img, p.Architecture, commit); err != nil {
			t.Fatal(err)
		}
		if err = checkServiceImage(img, data, platforms[p.Architecture]); err != nil {
			t.Fatalf("linux/%s: %v", p.Architecture, err)
		}
		delete(platforms, p.Architecture)
	}
	if len(platforms) != 0 {
		t.Fatalf("missing release architectures: %v", platforms)
	}
}

func checkServiceImage(img v1.Image, data []byte, machine elf.Machine) error {
	if err := live.VerifyStaticELF(data, machine); err != nil {
		return err
	}
	stream := mutate.Extract(img)
	defer func() { _ = stream.Close() }()
	hashes, err := live.ScratchExecutables(stream)
	if err != nil {
		return err
	}
	if len(hashes) != 1 || hashes["service"] != reviewHash(data) {
		return fmt.Errorf("image /service differs from the signed binary: %w", live.ErrVerification)
	}

	return nil
}
