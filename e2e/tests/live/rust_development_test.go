// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

const rustSmokeMarker = "Rust development smoke passed at "

func TestForgejoLayer_RustDevelopment(t *testing.T) {
	forForgejoConsumer(t, forgejoRustDevelopment)
}

func forgejoRustDevelopment(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
	t.Helper()
	ctx := workContext(t)
	tags := kanikoRoute(t, d)
	host := registryHost(t, d)
	image := publishKanikoJob(t, d, layer, pinnedImage(t, "RUST_DEVELOPMENT_IMAGE"))
	root := fixturePath(t, "rust-development")
	template := readFixtureBytes(t, filepath.Join(root, "development.yml.tmpl"))
	workflow := strings.NewReplacer("@ACTIONS@", layer.WebBaseURL+"/"+layer.OwnerRepo+"/.forgejo/actions/", "@PIN@", layer.SHA).Replace(string(template))
	repo := live.NewScratchRepo(ctx, t, d, "rust-dev", opts)
	guardImagePackages(ctx, t, d, repo)
	dest, err := name.NewRepository(host+"/"+strings.ToLower(repo.Owner+"/"+repo.Name), name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	main, err := d.PushTree(ctx, repo, root, live.Trigger{Kind: live.TriggerPush, BaseBranch: "main",
		Overlays: map[string]string{".forgejo/workflows/development.yml": workflow}})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": main}); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"CI_RUNNER_LABEL_CONTAINER": labelsJSON(tags), "CI_IMAGE_BUILDER_JOB_IMAGE": image,
		"DEVELOPMENT_IMAGE_REPOSITORY": dest.Name()}
	user, token := configureDevelopmentPublisher(t, d, repo, vars)
	run := pushRustDevelopment(t, d, repo, main)
	if err = d.VerifyOnlyRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	trace, err := d.SingleJobLog(ctx, run, "Check: Rust development", tags...)
	if err != nil || exposesToken(trace, user, token) || !strings.Contains(trace, rustSmokeMarker+run.HeadSHA) {
		t.Fatal("expected one routed Rust job with the development SHA and no credential disclosure")
	}
	checkForgejoRustDelivery(t, d, run, dest)
}

type developmentDriver interface {
	live.ForgeDriver
	VerifyDevelopmentRefs(ctx context.Context, repo live.Repo, branches map[string]string) error
}

func pushRustDevelopment(t *testing.T, d developmentDriver, repo live.Repo, main string) live.RunResult {
	t.Helper()
	ctx := workContext(t)
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	git("switch", "-c", "development")
	git("commit", "--allow-empty", "-m", "feat: build development binaries at a distinct revision")
	head := git("rev-parse", "HEAD")
	git("push", "origin", "development")
	defer func() {
		if refErr := d.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": main, "development": head}); refErr != nil {
			t.Error(refErr)
		}
	}()
	run, err := d.WaitForRun(ctx, repo, live.Trigger{Kind: live.TriggerPush, BaseBranch: "development", Workflow: "development.yml", HeadSHA: head, Timeout: 35 * time.Minute})
	if err != nil || !run.Succeeded() {
		t.Fatalf("Rust development run %s: %s: %v; %s", run.ID, run.Status, err, run.FailureMarkers())
	}
	run.Repo, run.HeadSHA = repo, head
	t.Logf("%s main=%s development=%s", run.WebURL, main, head)

	return run
}

func checkForgejoRustDelivery(t *testing.T, d *live.ForgejoDriver, run live.RunResult, dest name.Repository) {
	t.Helper()
	ctx := workContext(t)
	artifact := "fc-rust-dev-" + run.HeadSHA
	ids, err := d.RunArtifacts(ctx, run, artifact)
	if err != nil {
		t.Fatal(err)
	}
	body, err := d.ArtifactZip(ctx, run.Repo, ids[artifact], 256<<20)
	if err != nil {
		t.Fatal(err)
	}
	files, err := live.ReadRustArchive(body, run.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	checkRustRegistry(t, d, files, run.HeadSHA, dest)
}

func TestGitLab_RustDevelopment(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.GitLabDriver)
			if !ok {
				t.Skip("requires GitLab")
			}
			layer := publishedLayerFor(t, session, d)
			for _, visibility := range []string{"public", "private"} {
				t.Run(liveCase(t, visibility), func(t *testing.T) {
					gitlabRustDevelopment(t, d, layer, visibility == "private")
				})
			}
		})
	}
}

func gitlabRustDevelopment(t *testing.T, d *live.GitLabDriver, layer live.PublishedLayer, private bool) {
	t.Helper()
	tags := kanikoRoute(t, d)
	image := pinnedImage(t, "RUST_DEVELOPMENT_IMAGE")
	body := fmt.Sprintf(`workflow:
  rules:
    - if: '$CI_COMMIT_BRANCH == "development" && $CI_PIPELINE_SOURCE == "push"'
include:
  - component: %s/%s/check@%s
    inputs:
      forge-ci-repository: %s
      server-url: %s
      job-image: %s
      runner-tags: %s
      job-name: rust-development
      commands:
        - |
          # Keep the check component's policy wrapper and its verified engine
          # together on the workspace mount, outside Kaniko's cleanup.
          tools="$CI_PROJECT_DIR/.git/development-engine"
          install -D -m 0700 "$HELPERS_ENGINE_VERIFIED" "$tools/engine"
          export CI_OUTPUT="$tools/outputs.env"
          HELPERS_ENGINE_VERIFIED="$tools/engine" forge_ci_admin_path "$tools" \
            "$RC_ADMIN_LINT" "$RC_ADMIN_VULNERABILITIES" "$RC_ADMIN_APPLICATION_TESTS" "$RC_ADMIN_REPRODUCIBLE_BUILDS"
          CI_IMAGE_BUILDER=kaniko SOURCE_SHA="$CI_COMMIT_SHA" IMAGE_REF="$CI_REGISTRY_IMAGE" \
            REGISTRY_USER="$CI_REGISTRY_USER" REGISTRY_PASSWORD="$CI_REGISTRY_PASSWORD" bash ci/produce.sh
rust-development:
  retry: 0
  artifacts:
    paths: [development-artifacts/]
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.OwnerRepo, layer.WebBaseURL, image, labelsJSON(tags))
	project := live.NewScratchRepo(workContext(t), t, d, "rust-dev", live.RepoOpts{Private: private})
	main, err := d.PushTree(workContext(t), project, fixturePath(t, "rust-development"), live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{".gitlab-ci.yml": body},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyDevelopmentRefs(workContext(t), project, map[string]string{"main": main}); err != nil {
		t.Fatal(err)
	}
	run := pushRustDevelopment(t, d, project, main)
	files, err := d.RustArtifacts(workContext(t), run, tags, rustSmokeMarker+run.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := name.NewRepository(registryHost(t, d)+"/"+run.Repo.Owner+"/"+run.Repo.Name, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	checkRustRegistry(t, d, files, run.HeadSHA, repo)
}

// Independently exercise the consumer CLI against the same three digests
// whose files and labels we read back from the scratch registry.
func checkRustRegistry(t *testing.T, d live.ForgeDriver, files map[string][]byte, head string, repo name.Repository) {
	t.Helper()
	ctx := workContext(t)
	images, err := live.VerifyRustRegistry(files, head, repo, scratchRegistryOptions(ctx, t, d)...)
	if err != nil {
		t.Fatal(err)
	}
	if repo.RegistryStr() != registryHost(t, d) || len(images) != 3 {
		t.Fatal("expected three verified scratch registry images")
	}
	binary := buildLabCLI(t)
	dir := t.TempDir()
	auth := filepath.Join(dir, "config.json")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SSL_CERT_FILE=" + suite.session.CAFile()}
	credential := endpointOf(t, d).Credential
	login := exec.CommandContext(ctx, binary, "container", "login", "--registry", repo.RegistryStr(),
		"--registry-username", credential.Username, "--registry-password-file", "-", "--auth-file", auth)
	login.Dir, login.Env, login.Stdin = dir, env, strings.NewReader(credential.Token)
	if err := login.Run(); err != nil {
		t.Fatalf("scratch registry login: %v", err)
	}
	for digest, role := range images {
		check := func(revision string) ([]byte, []byte, error) {
			cmd := exec.CommandContext(ctx, binary, "container", "usable-digest", "--ref", repo.Digest(digest.String()).Name(),
				"--arch", "amd64", "--auth-file", auth, "--require-label", "org.opencontainers.image.revision="+revision,
				"--require-label", "org.opencontainers.image.version=v0.1.0-dev."+head[:12])
			var stderr bytes.Buffer
			cmd.Dir, cmd.Env, cmd.Stderr = dir, env, &stderr
			out, err := cmd.Output()

			return out, stderr.Bytes(), err
		}
		out, _, err := check(head)
		if err != nil || strings.TrimSpace(string(out)) != digest.String() {
			t.Fatalf("%s: usable-digest did not confirm %s: %v", role, digest, err)
		}
		out, diagnostic, err := check(strings.Repeat("0", len(head)))
		if err == nil || len(out) != 0 || !bytes.Contains(diagnostic, []byte("label org.opencontainers.image.revision does not match required value")) {
			t.Fatalf("%s: expected revision refusal without a digest", role)
		}
		t.Logf("%s: verified tagless image %s and rejected a different revision", role, digest)
	}
}

func TestOfflineRustDevelopmentReceipt(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires native linux/amd64")
	}
	cargo, err := exec.LookPath("cargo")
	if err != nil {
		t.Skip("requires Cargo")
	}
	busybox, err := exec.LookPath("busybox")
	if err != nil {
		t.Skip("requires BusyBox sha256sum")
	}
	tools := t.TempDir()
	if err = os.Symlink(busybox, filepath.Join(tools, "sha256sum")); err != nil {
		t.Fatal(err)
	}
	const prefix = "123456789abc"
	const version = "0.1.0-dev." + prefix
	target := t.TempDir()
	const arch = "x86_64-unknown-linux-gnu"
	cmd := exec.CommandContext(workContext(t), cargo, "build", "--locked", "--offline", "--release", "--bins", "--example", "receipt", "--target", arch, "--jobs", "1")
	cmd.Dir = fixturePath(t, "rust-development")
	cmd.Env = append(os.Environ(), "CARGO_TARGET_DIR="+target, "FIXTURE_VERSION="+version, "RUSTFLAGS=-C target-feature=+crt-static")
	if out, buildErr := cmd.CombinedOutput(); buildErr != nil {
		t.Fatalf("build Rust consumer: %v: %s", buildErr, out)
	}
	release := filepath.Join(target, arch, "release")
	writer := filepath.Join(release, "examples", "receipt")
	if err = live.VerifyStaticAMD64(readFixtureBytes(t, writer)); err != nil {
		t.Fatal(err)
	}
	files := rustBuildFiles(t, release, version)
	for format, width := range map[string]int{"sha1": 40, "sha256": 64} {
		t.Run(format, func(t *testing.T) {
			source := prefix + strings.Repeat("a", width-len(prefix))
			checkReducedTools(t, writer, tools, source, version, maps.Clone(files))
		})
	}
}

func rustBuildFiles(t *testing.T, dir, version string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range []string{"worker", "key-tool", "api-service", "load-generator"} {
		binary := filepath.Join(dir, name)
		out, err := exec.CommandContext(workContext(t), binary, "--version").Output()
		if err != nil || strings.TrimSpace(string(out)) != name+" "+version {
			t.Fatalf("%s version %q: %v", name, out, err)
		}
		files["linux-amd64/"+name+"-linux-amd64"] = readFixtureBytes(t, binary)
	}

	return files
}

func checkReducedTools(t *testing.T, writer, tools, source, version string, files map[string][]byte) {
	t.Helper()
	repo := publishRustImages(t, files, source, version)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "linux-amd64"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(sha, v string) error {
		cmd := exec.CommandContext(workContext(t), writer)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + tools, "SOURCE_SHA=" + sha, "FIXTURE_VERSION=" + v}

		return cmd.Run()
	}
	if err := run(source, version); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "receipt.json")
	files["receipt.json"] = readFixtureBytes(t, file)
	checkRustDelivery(t, files, source)
	if images, err := live.VerifyRustRegistry(files, source, repo); err != nil || len(images) != 3 {
		t.Fatalf("expected three verified Rust images: %v", err)
	}
	if err := remote.Write(repo.Tag("unexpected"), empty.Image); err != nil {
		t.Fatal(err)
	}
	if _, err := live.VerifyRustRegistry(files, source, repo); err == nil || !strings.Contains(err.Error(), "published 1 tags") {
		t.Fatalf("expected tag refusal: %v", err)
	}
	if run(`invalid"source`, version) == nil || run(source, "wrong-version") == nil {
		t.Fatal("accepted invalid source or version")
	}
	if err := os.Remove(filepath.Join(dir, "worker-image.json")); err != nil {
		t.Fatal(err)
	}
	if run(source, version) == nil || !bytes.Equal(files["receipt.json"], readFixtureBytes(t, file)) {
		t.Fatal("missing artifact accepted or failed generation replaced valid receipt")
	}
}

func publishRustImages(t *testing.T, files map[string][]byte, source, version string) name.Repository {
	t.Helper()
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(server.Close)
	repo, err := name.NewRepository(server.Listener.Addr().String()+"/scratch/rust", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	for role, paths := range map[string][]string{
		"worker":         {"worker", "usr/local/bin/key-tool"},
		"api-service":    {"api-service"},
		"load-generator": {"usr/local/bin/load-generator"},
	} {
		entries := make(map[string][]byte, len(paths))
		for _, path := range paths {
			entries[path] = files["linux-amd64/"+filepath.Base(path)+"-linux-amd64"]
		}
		img := scratchFixtureImage(t, entries, source, version)
		hash, err := img.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if err = remote.Write(repo.Digest(hash.String()), img); err != nil {
			t.Fatal(err)
		}
		files[role+"-image.json"] = []byte(fmt.Sprintf(`{"sourceSHA":%q,"imageRef":%q,"digest":%q,"platform":"linux/amd64"}`, source, repo.Name(), hash.String()))
	}

	return repo
}

func scratchFixtureImage(t *testing.T, entries map[string][]byte, source, version string) v1.Image {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for file, data := range entries {
		if err := w.WriteHeader(&tar.Header{Name: file, Mode: 0o755, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	base, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: "amd64", Config: v1.Config{Labels: map[string]string{
		"org.opencontainers.image.revision": source, "org.opencontainers.image.version": "v" + version,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	img, err := mutate.AppendLayers(base, layer)
	if err != nil {
		t.Fatal(err)
	}

	return img
}

func checkRustDelivery(t *testing.T, files map[string][]byte, source string) {
	t.Helper()
	for _, prefix := range []string{"", "development-artifacts/"} {
		if _, err := live.ReadRustArchive(artifactZip(t, files, prefix), source); err != nil {
			t.Fatal(err)
		}
	}
	if live.VerifyRustReceipt(files, source[:12]+strings.Repeat("b", len(source)-12)) == nil {
		t.Fatal("accepted a different commit with the same version prefix")
	}
	checkRustImages(t, files)
	bad := maps.Clone(files)
	const tool = "linux-amd64/key-tool-linux-amd64"
	bad[tool] = files["linux-amd64/worker-linux-amd64"]
	if live.VerifyRustReceipt(bad, source) == nil {
		t.Fatal("accepted a substituted executable")
	}
	delete(bad, tool)
	bad["linux-amd64/unexpected"] = files[tool]
	if _, err := live.ReadRustArchive(artifactZip(t, bad, ""), source); err == nil {
		t.Fatal("accepted unexpected file")
	}
	checkResealedRust(t, files, source, tool)
}

func checkResealedRust(t *testing.T, files map[string][]byte, source, tool string) {
	t.Helper()
	bad := maps.Clone(files)
	var receipt struct {
		Source  string            `json:"sourceSHA"`
		Version string            `json:"version"`
		Files   map[string]string `json:"files"`
	}
	if err := json.Unmarshal(files["receipt.json"], &receipt); err != nil {
		t.Fatal(err)
	}
	arm := bytes.Clone(files[tool])
	arm[18], arm[19] = 183, 0
	for _, body := range [][]byte{[]byte("not ELF"), arm} {
		bad[tool] = body
		receipt.Files[tool] = fmt.Sprintf("%x", sha256.Sum256(body))
		data, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		bad["receipt.json"] = data
		if live.VerifyRustReceipt(bad, source) == nil {
			t.Fatal("accepted invalid executable after rehashing")
		}
	}
}

func checkRustImages(t *testing.T, files map[string][]byte) {
	t.Helper()
	for role, paths := range live.RustImagePaths() {
		hashes := map[string]string{}
		for _, file := range paths {
			hashes[file] = fmt.Sprintf("%x", sha256.Sum256(files["linux-amd64/"+filepath.Base(file)+"-linux-amd64"]))
		}
		if err := live.VerifyRustImage(files, role, hashes); err != nil {
			t.Fatal(err)
		}
		hashes["other"] = hashes[paths[0]]
		if live.VerifyRustImage(files, role, hashes) == nil {
			t.Fatal("accepted additional binary")
		}
		delete(hashes, "other")
		hashes[paths[0]] = strings.Repeat("0", 64)
		if live.VerifyRustImage(files, role, hashes) == nil {
			t.Fatal("accepted substituted binary")
		}
		delete(hashes, paths[0])
		if live.VerifyRustImage(files, role, hashes) == nil {
			t.Fatal("accepted missing binary")
		}
	}
}
