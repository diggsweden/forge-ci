// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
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
	"gopkg.in/yaml.v3"
)

// The original npm lifecycle runs after the source image, outside the
// snapshot producer matrix. Only the publisher receives the registry token.
const npmDevelopmentPlan = `containers:
  - name: application
    container-file: Containerfile
    context: .
    platforms: linux/amd64
    enable-slsa: false
`

func npmDevelopmentWorkflow(t *testing.T, layer live.PublishedLayer, image string) string {
	t.Helper()
	template := readFixtureBytes(t, filepath.Join(fixturePath(t, "npm-development"), "development.yml.tmpl"))

	return strings.NewReplacer("@ACTIONS@", layer.WebBaseURL+"/"+layer.OwnerRepo+"/.forgejo/actions/",
		"@ENGINE@", layer.OwnerRepo, "@PIN@", layer.SHA, "@IMAGE@", image).Replace(string(template))
}

func TestForgejoLayer_NPMApplicationDevelopment(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		ctx := workContext(t)
		workflow := npmDevelopmentWorkflow(t, layer, pinnedImage(t, "NPM_IMAGE"))
		repo := live.NewScratchRepo(ctx, t, d, "npm-dev", opts)
		image, err := name.NewRepository(registryHost(t, d)+"/"+strings.ToLower(repo.Owner+"/"+repo.Name), name.StrictValidation)
		if err != nil {
			t.Fatal(err)
		}
		main, err := d.PushTree(ctx, repo, fixturePath(t, "npm-development"), live.Trigger{
			Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{
				".forgejo/workflows/development.yml": workflow, ".forge-ci/npm-application.yml": npmDevelopmentPlan,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		git := fixtureGit(ctx, t, d, dir)
		git("clone", "--branch", "main", repo.CloneURL, ".")
		git("switch", "-c", "snapshot-check")
		if err = os.WriteFile(filepath.Join(dir, "source.txt"), []byte("snapshot-check\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git("commit", "-am", "feat: identify selected npm source")
		head := git("rev-parse", "HEAD")
		git("push", "origin", "snapshot-check")
		defer func() {
			if refErr := d.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": main, "snapshot-check": head}); refErr != nil {
				t.Error(refErr)
			}
		}()
		for _, tag := range []string{snapshotTag(head), snapshotTag(head) + "-amd64"} {
			pkg := d.SnapshotPackage(repo, tag)
			if exists, lookupErr := pkg.Present(ctx); lookupErr != nil || exists {
				t.Fatalf("snapshot tag not available: %s: %v", tag, lookupErr)
			}
			cleanupPackage(t, repo, pkg)
		}
		vars := map[string]string{
			"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags), "CI_RUNNER_LABEL_CONTAINER": labelsJSON(kanikoRoute(t, d)),
			"CI_IMAGE_BUILDER": "kaniko", "CI_IMAGE_BUILDER_JOB_IMAGE": publishKanikoJob(t, d, layer, pinnedImage(t, "KANIKO_IMAGE")),
			"SERVICE_IMAGE_REPOSITORY": image.Name(),
		}
		configureDevelopmentPublisher(t, d, repo, vars)
		run, err := d.DispatchDevelopment(ctx, repo, main, "snapshot-check", head)
		if err != nil || !run.Succeeded() {
			t.Fatalf("development run %s (%s): %s: %v; %s", run.ID, run.WebURL, run.Status, err, run.FailureMarkers())
		}
		t.Logf("%s main=%s source=%s", run.WebURL, main, head)
		if err = d.VerifyOnlyRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err = d.VerifyJobMarker(ctx, run, "checked-package", "NPM_APPLICATION_ORACLE_OK:"+head, layer.RunnerTags); err != nil {
			t.Fatal(err)
		}
		receipts := checkRetainedNPM(t, d, run, head)
		index, err := remote.Index(image.Tag(snapshotTag(head)), scratchRegistryOptions(ctx, t, d)...)
		if err != nil {
			t.Fatal(err)
		}
		checkNPMImage(t, index, image.Name(), head, receipts)
	})
}

func configureDevelopmentPublisher(t *testing.T, d *live.ForgejoDriver, repo live.Repo, vars map[string]string) (string, string) {
	t.Helper()
	const secret = "DEVELOPMENT_REGISTRY_TOKEN"
	var secrets map[string]string
	var password string
	if path, set := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER"); set {
		var err error
		password, err = d.ConfigurePackagePublisher(workContext(t), repo, path, secret)
		if err != nil {
			t.Fatal(err)
		}
		vars["DEVELOPMENT_REGISTRY_USERNAME"] = repo.Owner
	} else {
		password = strings.TrimSpace(string(readFixtureBytes(t, requiredEnv(t, "REGISTRY_PASSWORD_FILE"))))
		if password == "" {
			t.Fatal("empty snapshot publisher password")
		}
		secrets = map[string]string{secret: password}
		vars["DEVELOPMENT_REGISTRY_USERNAME"] = requiredEnv(t, "REGISTRY_USERNAME")
	}
	if err := d.ConfigureAuth(workContext(t), repo, secrets, vars); err != nil {
		t.Fatal(err)
	}

	return vars["DEVELOPMENT_REGISTRY_USERNAME"], password
}

func checkNPMImage(t *testing.T, index v1.ImageIndex, repo, head string, receipts []byte) {
	t.Helper()
	children, err := snapshotChildren(index, []string{"linux/amd64"}, head)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := index.Digest()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`[{"version":1,"source_sha":%q,"source_branch":"snapshot-check","name":"application",
		"image_repository":%q,"tag":%q,"digest":%q,"ref":%q,"platforms":["linux/amd64"]}]`,
		head, repo, snapshotTag(head), digest.String(), repo+"@"+digest.String())
	if !sameSnapshotJSON(receipts, want) {
		t.Fatal("npm publication receipt differs from selected source or registry")
	}
	hash, err := v1.NewHash(children[snapshotTag(head)+"-amd64"])
	if err != nil {
		t.Fatal(err)
	}
	img, err := index.Image(hash)
	if err != nil {
		t.Fatal(err)
	}
	stream := mutate.Extract(img)
	defer func() { _ = stream.Close() }()
	if err = verifyNPMSource(stream, readFixtureBytes(t, filepath.Join(fixturePath(t, "npm-development"), "cli.js"))); err != nil {
		t.Fatalf("npm image content: %v", err)
	}
}

func verifyNPMSource(stream io.Reader, cli []byte) error {
	return verifyScratchFiles(stream, map[string][]byte{"source.txt": []byte("snapshot-check\n"), "cli.js": cli})
}

func verifyScratchFiles(stream io.Reader, want map[string][]byte) error {
	bounded := &io.LimitedReader{R: stream, N: 1 << 20}
	reader := tar.NewReader(bounded)
	for {
		h, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		file := strings.TrimPrefix(h.Name, "/")
		expected, ok := want[file]
		if !ok || h.Typeflag != tar.TypeReg || h.Size != int64(len(expected)) {
			return live.ErrVerification
		}
		data, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(data, expected) {
			return live.ErrVerification
		}
		delete(want, file)
	}
	if bounded.N == 0 || len(want) != 0 {
		return live.ErrVerification
	}

	return nil
}

func checkRetainedNPM(t *testing.T, d *live.ForgejoDriver, run live.RunResult, head string) []byte {
	t.Helper()
	artifact := "npm-application-" + head
	ids, err := d.RunArtifacts(workContext(t), run, artifact, "snapshot-images-plan", "snapshot-images-context",
		"snapshot-images-layout-application-amd64", "snapshot-images-receipt-application", "snapshot-images-evidence-application", "snapshot-images")
	if err != nil {
		t.Fatal(err)
	}
	body, err := d.ArtifactZip(workContext(t), run.Repo, ids[artifact], 256<<20)
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "fci-development-0.1.0.tgz"
	files, err := live.ReadArtifactZip(body, "", map[string]int64{pkg: 1 << 20, "SHA256SUMS": 256, "source-sha.txt": 65}, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x  retained-package/%s\n", sha256.Sum256(files[pkg]), pkg)
	if string(files["source-sha.txt"]) != head+"\n" || string(files["SHA256SUMS"]) != sum {
		t.Fatal("retained npm package differs from the selected source or its receipt")
	}
	if err := verifyNPMPackage(t, files[pkg]); err != nil {
		t.Fatalf("retained npm archive: %v", err)
	}

	return forgejoSnapshotArtifacts(t, d, run, ids, head).Receipts
}

func verifyNPMPackage(t *testing.T, archive []byte) error {
	t.Helper()
	stream, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	root := fixturePath(t, "npm-development")
	if err = verifyScratchFiles(stream, map[string][]byte{
		"package/source.txt":   []byte("snapshot-check\n"),
		"package/cli.js":       readFixtureBytes(t, filepath.Join(root, "cli.js")),
		"package/package.json": readFixtureBytes(t, filepath.Join(root, "package.json")),
	}); err != nil {
		return err
	}
	tail, err := io.ReadAll(io.LimitReader(stream, 65537))
	if err != nil || len(tail) > 65536 || len(bytes.Trim(tail, "\x00")) != 0 {
		return live.ErrVerification
	}

	return nil
}

func TestOfflineNPMImageSource(t *testing.T) {
	for _, source := range []string{"snapshot-check\n", "main\n", "snapshot-false\n"} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for file, data := range map[string]string{"source.txt": source, "cli.js": "cli"} {
			if err := tw.WriteHeader(&tar.Header{Name: file, Size: int64(len(data)), Mode: 0o644}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := verifyNPMSource(&buf, []byte("cli")); (err == nil) != (source == "snapshot-check\n") {
			t.Fatalf("unexpected result for source %q: %v", source, err)
		}
	}
}

func TestOfflineNPMDevelopment(t *testing.T) {
	layer := live.PublishedLayer{WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/layer", SHA: strings.Repeat("a", 40)}
	body := npmDevelopmentWorkflow(t, layer, "lab.invalid/npm@sha256:"+strings.Repeat("b", 64))
	var workflow struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil || len(workflow.Jobs) != 2 || strings.Contains(body, "@PIN@") {
		t.Fatalf("invalid npm development workflow: %v", err)
	}
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if _, err := exec.LookPath("npm"); err != nil || cli == "" {
		t.Skip("requires npm and FORGE_CI_TEST_BINARY")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixturePath(t, "npm-development"))); err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"main", "snapshot-check"} {
		if err := os.WriteFile(filepath.Join(dir, "source.txt"), []byte(branch+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// #nosec G702 -- operator-selected local CLI, offline fixture lifecycle.
		build := exec.CommandContext(workContext(t), cli, "build", "npm", "run", "--build-sbom=false")
		build.Dir, build.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "npm_config_offline=true"}
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("npm pack: %v: %s", err, out)
		}
		pkg := readFixtureBytes(t, filepath.Join(dir, "fci-development-0.1.0.tgz"))
		if err := verifyNPMPackage(t, pkg); (err == nil) != (branch == "snapshot-check") {
			t.Fatalf("retained package for %s: %v", branch, err)
		}
		oracle := exec.CommandContext(workContext(t), "bash", "npm-oracle.sh", dir)
		oracle.Dir, oracle.Env = dir, build.Env
		out, err := oracle.CombinedOutput()
		if (err == nil) != (branch == "snapshot-check") || branch == "main" && !strings.Contains(string(out), "unexpected installed source: main") {
			t.Fatalf("installed %s: %v: %s", branch, err, out)
		}
	}
}
