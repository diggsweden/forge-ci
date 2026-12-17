// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// DefaultGoJobImage is a digest-pinned Go toolchain image with bash, git, curl,
// and sha256sum for running Forge CI PR checks without external installs.
const DefaultGoJobImage = "docker.io/library/golang:1.27.4-trixie@sha256:b54b2639de8c1bfe538ec5ffc45f29b1932235ac5f6d63c059853646677112d9"

// PublishedLayer describes a local forge-ci checkout pushed into a disposable
// scratch repository on a lab forge alongside its checksum-bound engines.
type PublishedLayer struct {
	EngineDigest          string // linux/amd64 pin for single-platform callers
	Repo                  Repo
	SHA                   string
	WebBaseURL            string
	Host                  string
	OwnerRepo             string
	RunnerTags            []string
	SSHBaseURL            string
	SSHHostKeyFingerprint string
	renderers             *rendererMirror // shared by copies of this suite's GitLab layer
}

type rendererMirror struct {
	mu      sync.Mutex
	digests map[string]string
}

// PublishScratchLayer pushes sourceDir's HEAD to a new scratch repo and
// publishes the verified engines needed by the endpoint's runners.
func PublishScratchLayer(ctx context.Context, session *labclient.Session, endpoint labcontract.Endpoint, sourceDir string) (PublishedLayer, error) {
	sha, err := cleanLayerHEAD(ctx, sourceDir)
	if err != nil {
		return PublishedLayer{}, err
	}

	tmpBinDir, err := os.MkdirTemp("", "forge-ci-e2e-engine-*")
	if err != nil {
		return PublishedLayer{}, fmt.Errorf("create engine build dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpBinDir) }()

	engines, err := buildLayerEngines(ctx, endpoint, sourceDir, sha, tmpBinDir)
	if err != nil {
		return PublishedLayer{}, err
	}
	client, err := session.Client(endpoint)
	if err != nil {
		return PublishedLayer{}, err
	}

	handle, err := session.NewRepository(ctx, endpoint, "layer", labclient.Public)
	if err != nil {
		return PublishedLayer{}, fmt.Errorf("create scratch layer repo on %s: %w", endpoint.Name, discardScratchRepo(ctx, handle, err))
	}

	layerRepo := scratchRepo(handle)

	if pushErr := pushLayerHead(ctx, session, endpoint, sourceDir, layerRepo.CloneURL, sha); pushErr != nil {
		return PublishedLayer{}, discardScratchRepo(ctx, handle, pushErr)
	}

	if upErr := uploadEnginePackages(ctx, client, endpoint, layerRepo, engines); upErr != nil {
		return PublishedLayer{}, discardScratchRepo(ctx, handle, upErr)
	}

	sshBaseURL, sshFP := endpointSSH(endpoint)

	layer := PublishedLayer{
		EngineDigest:          engines[0].digest,
		Repo:                  layerRepo,
		SHA:                   sha,
		WebBaseURL:            strings.TrimRight(endpoint.WebBaseURL, "/"),
		Host:                  endpoint.Host(),
		OwnerRepo:             layerRepo.Owner + "/" + layerRepo.Name,
		RunnerTags:            restrictedRunnerTags(endpoint),
		SSHBaseURL:            sshBaseURL,
		SSHHostKeyFingerprint: sshFP,
	}
	if endpoint.Forge == labcontract.GitLab {
		layer.renderers = &rendererMirror{digests: make(map[string]string)}
	}

	return layer, nil
}

const defaultEngineArch = "amd64"

type enginePackage struct {
	arch, digest, path string
}

func buildLayerEngines(ctx context.Context, endpoint labcontract.Endpoint, dir, sha, out string) ([]enginePackage, error) {
	// The shared layer's default pin is amd64. Forgejo's setup action reads
	// the runner-native checksum from the layer for multi-platform jobs.
	arches := []string{defaultEngineArch}
	if _, ok := endpoint.Runners.Ordinary(labcontract.LinuxARM64); endpoint.Forge == labcontract.Forgejo && ok {
		arches = append(arches, "arm64")
	}
	engines := make([]enginePackage, 0, len(arches))
	for _, arch := range arches {
		digest, err := readRecordedEngineDigest(dir, arch)
		if err != nil {
			return nil, fmt.Errorf("linux/%s: %w", arch, err)
		}
		engine := enginePackage{arch: arch, digest: digest, path: filepath.Join(out, "forge-ci-linux-"+arch)}
		if err := engine.build(ctx, dir, sha); err != nil {
			return nil, err
		}
		engines = append(engines, engine)
	}

	return engines, nil
}

// PublishRuntimeEngine serves the native CLI from the runtime project's own
// package registry, as required by the unmodified GitLab build job.
func (d *GitLabDriver) PublishRuntimeEngine(ctx context.Context, repo Repo, layer PublishedLayer, sourceDir, binPath string) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	engine := enginePackage{arch: defaultEngineArch, digest: layer.EngineDigest, path: binPath}
	if err := engine.build(ctx, sourceDir, layer.SHA); err != nil {
		return err
	}

	return uploadEnginePackages(ctx, d.client, d.endpoint, repo, []enginePackage{engine})
}

func (e enginePackage) build(ctx context.Context, dir, sha string) error {
	if err := buildEngineBinary(ctx, dir, e.arch, e.path); err != nil {
		return err
	}
	if err := VerifyFileSHA256(e.path, e.digest); err != nil {
		return err
	}

	return unchangedLayer(ctx, dir, sha)
}

func unchangedLayer(ctx context.Context, dir, sha string) error {
	current, err := cleanLayerHEAD(ctx, dir)
	if err != nil || current != sha {
		return fmt.Errorf("layer changed while building: %w", errors.Join(err, ErrVerification))
	}

	return nil
}

func cleanLayerHEAD(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("FORGE_CI_TEST_SOURCE is required to publish a scratch layer: %w", ErrMissingInput)
	}
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=normal")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("check layer source: %w", err)
	}
	if len(out) != 0 {
		return "", fmt.Errorf("scratch layer requires a clean checkout: %w", ErrVerification)
	}

	return resolveGitHEAD(ctx, dir, formatSHA1)
}

func endpointSSH(endpoint labcontract.Endpoint) (string, string) {
	// SSH.BaseURL is the operator's route. Jobs reach the same pinned
	// server on the runner network, which may use another host and port.
	authority := labcontract.RunnerSSHAuthority(endpoint.Host())
	if endpoint.SSH == nil || endpoint.SSH.HostKeyFingerprint == "" || authority == "" {
		return "", ""
	}

	return "ssh://git@" + authority, endpoint.SSH.HostKeyFingerprint
}

func resolveGitHEAD(ctx context.Context, dir, format string) (string, error) {
	// #nosec G204 -- dir is an operator-supplied local forge-ci checkout.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD in %s: %w", dir, err)
	}

	sha := strings.TrimSpace(string(out))
	if !matchesFormat(sha, format) {
		return "", fmt.Errorf("expected %s HEAD in %s, got %q: %w", format, dir, sha, ErrVerification)
	}

	return sha, nil
}

// Match _forge_ci_recorded in .engine/bin/lib-forge-ci.sh: mapfile reads
// one line and read -r splits its fields on spaces and tabs.
var engineRecord = regexp.MustCompile(`^[ \t]*([0-9a-f]{64})[ \t]+bin/forge-ci[ \t]*\n?$`)

func readRecordedEngineDigest(sourceDir, arch string) (string, error) {
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return "", fmt.Errorf("open source root %s: %w", sourceDir, err)
	}
	defer func() { _ = root.Close() }()

	path := filepath.Join(".engine", "bin", "forge-ci-linux-"+arch+".sha256")
	info, err := root.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("stat recorded engine checksum: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular engine checksum file: %w", ErrVerification)
	}
	raw, err := root.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read recorded engine checksum: %w", err)
	}

	match := engineRecord.FindSubmatch(raw)
	if match == nil {
		return "", fmt.Errorf("invalid engine checksum file content: %w", ErrVerification)
	}

	return string(match[1]), nil
}

func buildEngineBinary(ctx context.Context, sourceDir, arch, outPath string) error {
	// #nosec G204 -- executes the repository's own deterministic build script.
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(sourceDir, "scripts", "ci", "engine-binary.sh"), "build", arch, outPath)
	cmd.Dir = sourceDir

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build forge-ci engine binary (%s): %w\n%s", arch, err, string(out))
	}

	return nil
}

func pushLayerHead(ctx context.Context, session *labclient.Session, endpoint labcontract.Endpoint, sourceDir, cloneURL, sha string) error {
	cmd, err := session.Git(ctx, endpoint, sourceDir, "push", "--force", cloneURL, sha+":refs/heads/main")
	if err != nil {
		return fmt.Errorf("prepare layer git push: %w", err)
	}

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("push scratch layer to %s: %w\n%s", endpoint.Name, err, string(out))
	}

	return nil
}

func uploadEnginePackages(
	ctx context.Context,
	client labHTTP,
	endpoint labcontract.Endpoint,
	repo Repo,
	engines []enginePackage,
) error {
	publisher := packagePublisher{client: client, forge: endpoint.Forge}
	for _, engine := range engines {
		pkgURL, err := enginePackageURL(endpoint, repo, engine.digest, engine.arch)
		if err != nil {
			return err
		}
		if err := publisher.publishAndCheck(ctx, pkgURL, engine.digest, engine.path); err != nil {
			return fmt.Errorf("publish linux/%s engine: %w", engine.arch, err)
		}
	}

	return nil
}

// MirrorRenderer stages the exact pinned archive in the scratch layer. The
// renderer installer independently checks the checksum in the runner.
func (d *GitLabDriver) MirrorRenderer(ctx context.Context, layer PublishedLayer, renderer, version, digest string, data []byte) (string, error) {
	if _, err := d.repositoryHandle(layer.Repo); err != nil {
		return "", err
	}
	if !strings.HasPrefix(layer.Repo.Name, d.session.RunPrefix()) || layer.renderers == nil {
		return "", ErrVerification
	}

	return layer.stageRenderer(ctx, d, renderer, version, digest, data)
}

func (layer PublishedLayer) stageRenderer(ctx context.Context, driver *GitLabDriver, renderer, version, digest string, data []byte) (string, error) {
	file, err := RendererArchive(renderer, version, digest, data)
	if err != nil {
		return "", err
	}
	base := fmt.Sprintf("%s/projects/%d/packages/generic/%s", strings.TrimRight(driver.endpoint.APIBaseURL, "/"), layer.Repo.ID, renderer)
	target := fmt.Sprintf("%s/v%s/%s", base, version, file)
	size := int64(len(data))
	publisher := packagePublisher{client: driver.client, forge: driver.endpoint.Forge}

	mirror := layer.renderers
	mirror.mu.Lock()
	defer mirror.mu.Unlock()
	if mirror.digests[target] == digest {
		err = publisher.verifyPackage(ctx, target, digest, size)
	} else {
		err = publisher.publishPackage(ctx, target, digest, bytes.NewReader(data), size)
	}
	if err != nil {
		delete(mirror.digests, target)

		return "", err
	}
	mirror.digests[target] = digest

	return base, nil
}

// RendererArchive admits only the pinned Linux amd64 bytes before staging.
func RendererArchive(renderer, version, digest string, data []byte) (string, error) {
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) ||
		len(data) == 0 || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return "", ErrVerification
	}
	switch renderer {
	case "git-cliff":
		return "git-cliff-" + version + "-x86_64-unknown-linux-musl.tar.gz", nil
	case "git-chglog":
		return "git-chglog_" + version + "_linux_amd64.tar.gz", nil
	default:
		return "", ErrVerification
	}
}

type packagePublisher struct {
	client labHTTP
	forge  labcontract.Forge
}

func (p packagePublisher) publishAndCheck(ctx context.Context, pkgURL, digest, binPath string) error {
	// #nosec G304 -- binPath is created in a temp dir by PublishScratchLayer.
	file, err := os.Open(binPath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}

	return p.publishPackage(ctx, pkgURL, digest, file, info.Size())
}

func (p packagePublisher) publishPackage(ctx context.Context, pkgURL, digest string, file io.Reader, size int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, pkgURL, file)
	if err != nil {
		return err
	}

	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	p.client.Authorize(req)

	resp, err := p.client.HTTP().Do(req)
	if err != nil {
		return fmt.Errorf("upload package to %s: %w", pkgURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
		return fmt.Errorf("upload package HTTP %d: %w", resp.StatusCode, ErrHTTPStatus)
	}

	return p.verifyPackage(ctx, pkgURL, digest, size)
}

// A conflict can mean a cached engine, but only identical bytes are reusable.
func (p packagePublisher) verifyPackage(ctx context.Context, pkgURL, digest string, size int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pkgURL, http.NoBody)
	if err != nil {
		return err
	}
	// Forgejo's native runner downloads the layer owner's package anonymously.
	if p.forge == labcontract.GitLab {
		p.client.Authorize(req)
	}
	resp, err := p.client.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("read back package HTTP %d: %w", resp.StatusCode, ErrHTTPStatus)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(resp.Body, size+1))
	if err != nil {
		return err
	}
	if n != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return fmt.Errorf("package readback mismatch: %w", ErrVerification)
	}

	return nil
}

func enginePackageURL(endpoint labcontract.Endpoint, repo Repo, digest, arch string) (string, error) {
	switch endpoint.Forge {
	case labcontract.Forgejo:
		return fmt.Sprintf("%s/api/packages/%s/generic/forge-ci/%s/forge-ci-linux-%s",
			strings.TrimRight(endpoint.WebBaseURL, "/"), url.PathEscape(repo.Owner), digest, arch), nil
	case labcontract.GitLab:
		return fmt.Sprintf("%s/projects/%d/packages/generic/forge-ci/%s/forge-ci-linux-%s",
			strings.TrimRight(endpoint.APIBaseURL, "/"), repo.ID, digest, arch), nil
	default:
		return "", fmt.Errorf("upload engine package for forge %q: %w", endpoint.Forge, ErrUnsupported)
	}
}

func restrictedRunnerTags(endpoint labcontract.Endpoint) []string {
	pool, _ := endpoint.Runners.Ordinary(labcontract.LinuxAMD64)

	return pool.Tags
}
