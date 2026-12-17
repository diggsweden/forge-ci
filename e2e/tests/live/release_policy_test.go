// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

// The setup and verification phases share only the pre-dispatch registration.
type gitlabBuildahRelease struct {
	runner int64
}

type releaseOptions struct {
	buildah          *gitlabBuildahRelease
	releaseComponent string
	publicationRepo  *live.Repo
	objectFormat     string
	external         bool
	npmRecovery      bool
	reviewPolicy     string
	linkedPublisher  *linkedPublisher
	keepLatest       bool
	privateParent    bool
}

const chglogInputs = `      changelog-creator: git-chglog
      changelog-config: .chglog/config.yml
      commit-body-config: .chglog/config.yml
`

func (in releaseInputs) useChglog() bool {
	return in.kind == "cargo" || in.objectFormat == "sha256"
}

type releaseInputs struct {
	releaseOptions
	buildTags                                                              []string
	layer                                                                  live.PublishedLayer
	jobImage, renderer                                                     string
	kind, artifact, image, signer, keyHash, registry, publication, builder string
}

// TestOfflineReleasePolicies checks the real examples without opening a session.
func TestOfflineReleasePolicies(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	layer := live.PublishedLayer{SHA: "HEAD", OwnerRepo: "lab/fci-layer", Host: "lab.invalid", WebBaseURL: "https://lab.invalid", RunnerTags: []string{"restricted"}, SSHBaseURL: "ssh://git@lab.invalid", SSHHostKeyFingerprint: "SHA256:fixture"}
	t.Run("promotion-retry", func(t *testing.T) {
		serializationPolicy(t, layer, "lab/child", strings.Repeat("a", 40))
		body := retryWorkflow(t, layer, []live.Promotion{{Role: "go", Final: "registry.invalid/lab/app:v0.0.1-go"}})
		var jobs map[string]yaml.Node
		if err := yaml.Unmarshal([]byte(body), &jobs); err != nil {
			t.Fatal(err)
		}
		var job struct {
			Script    string   `yaml:"script"`
			After     []string `yaml:"after_script"`
			Artifacts struct {
				Paths []string `yaml:"paths"`
			} `yaml:"artifacts"`
		}
		node := jobs["Promote: images"]
		if err := node.Decode(&job); err != nil {
			t.Fatal(err)
		}
		if strings.Join(job.Artifacts.Paths, ",") != "_release-promote/" {
			t.Fatal("journal will not be retained")
		}
		cmd := exec.CommandContext(workContext(t), "bash", "-n")
		cmd.Stdin = strings.NewReader(job.Script + "\n" + strings.Join(job.After, "\n"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	})
	for _, trial := range []string{"go", "go-sha256", "go-retention", "cargo", "npm", "maven", "container", "container-buildah", "base"} {
		t.Run(trial, func(t *testing.T) {
			kind, format, _ := strings.Cut(trial, "-")
			in := releaseInputs{layer: layer, kind: kind, artifact: "e2e-app", image: "lab.invalid/build@sha256:" + strings.Repeat("a", 64), signer: "lab.invalid/sign@sha256:" + strings.Repeat("b", 64), keyHash: strings.Repeat("c", 64), registry: "registry.invalid", publication: "lab/fci-publication", builder: "lab.invalid/builder@sha256:" + strings.Repeat("d", 64)}
			switch format {
			case "retention":
				in.keepLatest = true
			case "buildah":
				in.buildah = &gitlabBuildahRelease{}
			default:
				in.objectFormat = format
			}
			in.jobImage = "lab.invalid/prepare@sha256:" + strings.Repeat("e", 64)
			if kind == "base" {
				t.Setenv("FORGE_CI_E2E_TRIVY_CACHE_DIR", "/opt/trivy")
				t.Setenv("FORGE_CI_E2E_TRIVY_MAX_AGE", "48h")
				t.Setenv("FORGE_CI_E2E_TRIVY_VULN_DB", "")
				t.Setenv("FORGE_CI_E2E_TRIVY_JAVA_DB", "")
			}
			in.buildTags = []string{"kaniko-userns"}
			if in.buildah != nil {
				in.buildTags = []string{"privileged"}
			}
			const mirror = "https://lab.invalid/lab/renderer/raw/commit/abc123"
			in.renderer = "      changelog-renderer-base-url: " + mirror + "\n"
			prepare := checkForgejoReleaseInputs(t, in)
			if prepare["changelog-renderer-base-url"] != mirror {
				t.Fatal("missing renderer mirror in prepare job")
			}
			var policy struct {
				Include []struct {
					Component string         `yaml:"component"`
					Inputs    map[string]any `yaml:"inputs"`
				} `yaml:"include"`
			}
			data := in.gitlab(live.Repo{Owner: "lab", Name: "fci-app"}, "fixture ssh-ed25519 test\n")
			if err := yaml.Unmarshal([]byte(data), &policy); err != nil {
				t.Fatal(err)
			}
			if len(policy.Include) != 1 || policy.Include[0].Component != "lab.invalid/lab/fci-layer/release@HEAD" {
				t.Fatal("missing GitLab release component")
			}
			if trial == "container" {
				wrapped := in
				wrapped.releaseComponent = "lab.invalid/lab/checkpoint/release@" + strings.Repeat("f", 40)
				got := wrapped.gitlab(live.Repo{Owner: "lab", Name: "fci-app"}, "fixture ssh-ed25519 test\n")
				if got != strings.Replace(data, policy.Include[0].Component, wrapped.releaseComponent, 1) {
					t.Fatal("recovery must replace only the component coordinate")
				}
			}
			inputs := policy.Include[0].Inputs
			checkReleaseRenderer(t, in, prepare, inputs)
			checkGitLabReleaseInputs(t, in, inputs)
		})
	}
}

func TestOfflineBuildahReleaseScope(t *testing.T) {
	const artifact = "e2e-release-service"
	t.Setenv("LAB_ENDPOINTS", "gitlab")
	t.Setenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE", "1")
	t.Setenv("FORGE_CI_E2E_PROVISION_RELEASE", "")
	opts := releaseOptions{buildah: &gitlabBuildahRelease{}}
	if !opts.allowBuildah("gitlab", "container", artifact) ||
		opts.allowBuildah("forgejo", "container", artifact) || opts.allowBuildah("gitlab", "base", artifact) ||
		opts.allowBuildah("gitlab", "container", "e2e-other") {
		t.Fatal("expected only the GitLab release-service container fixture")
	}
	for _, tc := range []struct{ key, value string }{
		{"LAB_ENDPOINTS", ""}, {"LAB_ENDPOINTS", "forgejo,gitlab"},
		{"FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE", ""}, {"FORGE_CI_E2E_PROVISION_RELEASE", "external"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if opts.allowBuildah("gitlab", "container", artifact) {
				t.Fatal("accepted implicit, mixed or externally provisioned release")
			}
		})
	}
	opts.external = true
	if opts.allowBuildah("gitlab", "container", artifact) {
		t.Fatal("accepted external fixture")
	}
}

type forgejoReleaseJob struct {
	Secrets map[string]string `yaml:"secrets"`
	With    map[string]string `yaml:"with"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []struct {
		Uses string            `yaml:"uses"`
		With map[string]string `yaml:"with"`
	} `yaml:"steps"`
	Container struct {
		Image string `yaml:"image"`
	} `yaml:"container"`
}

func checkForgejoReleaseInputs(t *testing.T, in releaseInputs) map[string]string {
	t.Helper()
	body := in.forgejo(t, map[string]string{})
	if forgejoReleaseFixture(in.kind) {
		body = in.disposableForgejoWorkflow(t, body)
	}
	var workflow struct {
		Jobs map[string]forgejoReleaseJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	producer := "build"
	if in.kind == "base" {
		producer = "inventory"
	}
	prepare, build, sign := workflow.Jobs["prepare"].With, workflow.Jobs[producer], workflow.Jobs["sign-and-publish"].With
	if in.keepLatest && sign["release-asset-retention"] != "1" || !in.keepLatest && sign["release-asset-retention"] != "" {
		t.Fatal("unexpected Forgejo release retention policy")
	}
	checkVersionPolicy(t, in, prepare, body)
	if prepare["verify-release-request-signature"] != "true" || build.Outputs["dist-digest"] == "" || sign["dist-digest"] != "${{ needs."+producer+".outputs.dist-digest }}" || sign["signer-image"] != in.signer {
		t.Fatal("missing verified request or build-to-signer digest chain")
	}
	for _, step := range build.Steps {
		if step.Uses != "" && !strings.Contains(step.Uses, in.layer.OwnerRepo+"/") {
			t.Fatalf("unbound action %s", step.Uses)
		}
	}
	if forgejoReleaseFixture(in.kind) {
		checkForgejoFixtureAuthority(t, in, workflow.Jobs, producer, body)
	}

	return prepare
}

func checkForgejoFixtureAuthority(t *testing.T, in releaseInputs, jobs map[string]forgejoReleaseJob, producer, body string) {
	t.Helper()
	prepare, build, sign := jobs["prepare"].With, jobs[producer], jobs["sign-and-publish"].With
	if (fileReleaseFixture(in.kind) && build.Container.Image != in.image) || len(build.Secrets) != 0 {
		t.Fatal("expected pinned family build image without delegated secrets")
	}
	if prepare["release-token-source"] != "job" || sign["release-token-source"] != "job" {
		t.Fatal("expected job-token selection on both trusted calls")
	}
	for name, job := range jobs {
		if _, bound := job.Secrets["RELEASE_TOKEN"]; bound {
			t.Fatal("native job tokens must be resolved inside the called jobs")
		}
		if in.kind == "base" && name != "base" && name != "flavors" && job.Secrets["RELEASE_REGISTRY_TOKEN"] != "" {
			t.Fatalf("unexpected registry authority on %s", name)
		}
	}
	if in.kind == "base" {
		for _, name := range []string{"base-plan", "flavors-plan"} {
			job := jobs[name]
			if job.Container.Image != in.signer || len(job.Secrets) != 0 {
				t.Fatalf("expected pinned planning tools without delegated secrets on %s", name)
			}
		}
		for _, name := range []string{"base", "flavors"} {
			job := jobs[name]
			if job.With["publish-image"] != in.jobImage || job.With["trivy-cache-dir"] != "/opt/trivy" || job.With["trivy-db-max-age"] != "48h" {
				t.Fatalf("missing pinned scanner or database policy on %s", name)
			}
			if job.Secrets["RELEASE_REGISTRY_TOKEN"] != "${{ secrets.RELEASE_REGISTRY_TOKEN }}" || job.With["release-token-source"] != "" {
				t.Fatalf("expected only registry publication authority on %s", name)
			}
		}
	}
	if in.kind == "maven" {
		steps := jobs["publish-package"].Steps
		if len(steps) != 1 || steps[0].With["token"] != "${{ secrets.MAVEN_PACKAGE_TOKEN }}" ||
			strings.Count(body, "secrets.MAVEN_PACKAGE_TOKEN") != 1 {
			t.Fatal("expected package authority only on the Maven publisher")
		}
	}
}

func checkGitLabReleaseInputs(t *testing.T, in releaseInputs, inputs map[string]any) {
	t.Helper()
	if inputs["job-image"] != in.jobImage || in.kind == "npm" && inputs["runtime-image-node"] != in.image {
		t.Fatal("expected separate release preparation and family images")
	}
	builder, tags := "kaniko", "[kaniko-userns]"
	if in.buildah != nil {
		builder, tags = "buildah", "[privileged]"
	}
	if fmt.Sprint(inputs["build-runner-tags-linux-amd64"]) != tags || fmt.Sprint(inputs["signer-runner-tags"]) != "[restricted]" ||
		fmt.Sprint(inputs["runner-tags"]) != "[restricted]" || fmt.Sprint(inputs["build-runner-tags-linux-arm64"]) != "[]" {
		t.Fatal("incorrect builder or signer tags")
	}
	if inputs["consumer-project"] != "lab/fci-app" || inputs["publication-project"] != in.publication {
		t.Fatal("consumer/publication mismatch")
	}
	if in.kind == "base" || in.kind == "container" {
		if inputs["builder-job-image"] != in.builder || inputs["image-builder"] != builder || inputs["release-platforms"] != "linux/amd64" ||
			inputs["publication-image-repository"] != "registry.invalid/lab/fci-publication/fci-app" {
			t.Fatal("expected pinned native builder and separate publication repository")
		}
	}
	if in.kind == "container" && (inputs["runtime-image-go"] != in.image || inputs["release-images"] != true ||
		inputs["artifacts-config"] != ".forge-ci/artifacts.yml" || inputs["export-files"] != nil) {
		t.Fatal("expected the native image build from the Go release handoff")
	}
	if in.kind == "base" && (inputs["base-stages"] != "base tools+debug:base" || inputs["base-plan"] != "bash base-plan.sh") {
		t.Fatal("missing parent dependency in the base graph")
	}
	checkReleaseComponentInputs(t, in.layer, inputs)
}

func checkReleaseComponentInputs(t *testing.T, layer live.PublishedLayer, inputs map[string]any) {
	t.Helper()
	component, _, ok := strings.Cut(layerFile(t, layer, "templates/release.yml"), "\n---")
	if !ok {
		t.Fatal("missing component header")
	}
	var header struct {
		Spec struct {
			Inputs map[string]map[string]any `yaml:"inputs"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(component), &header); err != nil {
		t.Fatal(err)
	}
	for key, field := range header.Spec.Inputs {
		if _, optional := field["default"]; !optional && inputs[key] == nil {
			t.Errorf("missing required input %s", key)
		}
	}
	for key := range inputs {
		if _, ok := header.Spec.Inputs[key]; !ok {
			t.Errorf("unknown input %s", key)
		}
	}
}

func checkVersionPolicy(t *testing.T, in releaseInputs, prepare map[string]string, body string) {
	t.Helper()
	family := map[string]string{"cargo": "rust", "npm": "node", "maven": "java"}[in.kind]
	if family != "" && prepare["runtime-image-"+family] != in.image {
		t.Fatal("version job lacks the pinned family image")
	}
	if in.kind == "cargo" && (!strings.Contains(body, "/.forgejo/actions/build-cargo@"+in.layer.SHA) || prepare["cargo-lock-offline"] != "true" || prepare["changelog-creator"] != "git-chglog") {
		t.Fatal("expected pinned Cargo action and offline lockfile update")
	}
}

func requiredEnv(t *testing.T, suffix string) string {
	t.Helper()
	key := "FORGE_CI_E2E_" + suffix
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		t.Fatalf("%s is required for this scenario", key)
	}

	return value
}

func validHex256(value string) bool {
	return len(value) == 2*sha256.Size && strings.Trim(value, "0123456789abcdef") == ""
}

func pinnedImage(t *testing.T, suffix string) string {
	t.Helper()
	image := requiredEnv(t, suffix)
	repo, digest, _ := strings.Cut(image, "@sha256:")
	if !regexp.MustCompile(`^[a-zA-Z0-9._:/-]+$`).MatchString(repo) || !validHex256(digest) {
		t.Fatalf("%s must be a digest-pinned image", suffix)
	}

	return image
}

func layerFile(t *testing.T, layer live.PublishedLayer, path string) string {
	t.Helper()

	return readLayerFile(workContext(t), t, layer, path)
}

func readLayerFile(ctx context.Context, t *testing.T, layer live.PublishedLayer, path string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", "show", layer.SHA+":"+path)
	cmd.Dir = os.Getenv("FORGE_CI_TEST_SOURCE")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("read %s at %s: %v", path, layer.SHA, err)
	}

	return string(out)
}

// Use the checked-in consumer workflow at the exact commit deployed to the lab.
func (in releaseInputs) forgejo(t *testing.T, overlays map[string]string) string {
	t.Helper()
	example := "go-cli"
	switch in.kind {
	case "base":
		example = "base-images"
	case "maven":
		example = "maven-library"
	case "container":
		example = "go-service"
		// The example's sbom-go step selects container-first services. Its
		// image job separately consumes the already built executable.
		overlays[".forge-ci/artifacts.yml"] = strings.ReplaceAll(layerFile(t, in.layer, "examples/go-service/artifacts.yml"), "my-service", in.artifact)
		overlays[".forge-ci/images.yml"] = strings.NewReplacer("my-service", in.artifact, "Containerfile.forgejo", "Containerfile").Replace(
			layerFile(t, in.layer, "examples/go-service/artifacts-forgejo.yml"))
	}
	body := layerFile(t, in.layer, "examples/"+example+"/forgejo/release-workflow.yml")
	if in.kind == "base" && in.jobImage != "" {
		const anchor = "      image-plan-json:"
		if strings.Count(body, anchor) != 2 {
			t.Fatal("expected base and flavors lifecycle calls")
		}
		scanner := "      publish-image: " + in.jobImage + "\n" + scanJobInputs(t)
		body = strings.ReplaceAll(body, anchor, scanner+anchor)
	}
	body = strings.NewReplacer(
		"FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST", in.signer,
		"FORGE_HOST/OWNER/forge-ci-runtime-go-1.27@sha256:PIN_GO_IMAGE_DIGEST", in.image,
		"FORGE_HOST/OWNER/forge-ci-runtime-java-25@sha256:PIN_JAVA_IMAGE_DIGEST", in.image,
		"https://FORGE_HOST/OWNER/forge-ci", in.layer.WebBaseURL+"/"+in.layer.OwnerRepo,
		"OWNER/forge-ci", in.layer.OwnerRepo,
		"PIN_FORGE_CI_SHA", in.layer.SHA, "PIN_COSIGN_PUBLIC_KEY_SHA256", in.keyHash,
		"FIXME Release Bot", "Forge CI E2E", "FIXME-release-bot@example.com", "forge-ci-e2e@example.invalid",
		"FIXME-app", in.artifact, "FIXME-library", in.artifact, "FIXME-service", in.artifact,
		"./cmd/my-cli", ".", "./cmd/my-service", ".",
		`verify-release-request-signature: "false"`, `verify-release-request-signature: "true"`,
	).Replace(body)
	if in.kind == "cargo" || in.kind == "npm" {
		start := strings.Index(body, "      - name: Set up toolchain")
		end := strings.Index(body, "      - name: Upload dist/")
		if start < 0 || end < start {
			t.Fatal("unexpected build boundaries in release workflow")
		}
		family := "node"
		steps := `      - name: Build fixture
        env:
          FORGEJO_REPOSITORY: ${{ forgejo.repository }}
          RELEASE_TAG: ${{ needs.prepare.outputs.release-tag }}
          RELEASE_SHA: ${{ needs.prepare.outputs.release-sha }}
        run: bash .forge-ci/build-release.sh node
`
		if in.kind == "cargo" {
			family = "rust"
			steps = fmt.Sprintf(`      - uses: %s/%s/.forgejo/actions/build-cargo@%s
        with:
          version: ${{ needs.prepare.outputs.release-tag }}
          commit: ${{ needs.prepare.outputs.release-sha }}
          platforms: linux/amd64
          enable-build-sbom: 'false'
      - name: Pack canary archive and declare the release files
        env:
          RELEASE_TAG: ${{ needs.prepare.outputs.release-tag }}
        run: bash pack-release.sh
`, in.layer.WebBaseURL, in.layer.OwnerRepo, in.layer.SHA)
		}
		body = body[:start] + steps + body[end:]
		input := "      runtime-image-" + family + ": " + in.image + "\n"
		if in.kind == "cargo" {
			input += "      cargo-lock-offline: 'true'\n"
		}
		body = strings.Replace(body, "      bot-name:", input+"      bot-name:", 1)
	}
	if in.useChglog() {
		body = strings.Replace(body, "      bot-name:", chglogInputs+"      bot-name:", 1)
	}
	if in.keepLatest {
		const anchor = "      caller-workflow: release-workflow.yml\n"
		if strings.Count(body, anchor) != 1 {
			t.Fatal("expected one publication call for release retention")
		}
		body = strings.Replace(body, anchor, anchor+"      release-asset-retention: '1'\n", 1)
	}
	if in.renderer != "" {
		const anchor = "      bot-name:"
		if strings.Count(body, anchor) != 1 {
			t.Fatal("expected one prepare job for the pinned renderer")
		}
		body = strings.Replace(body, anchor, in.renderer+anchor, 1)
	}

	return body
}

func checkReleaseRenderer(t *testing.T, in releaseInputs, forgejo map[string]string, gitlab map[string]any) {
	t.Helper()
	if in.objectFormat != "sha256" && in.kind != "cargo" {
		if forgejo["changelog-creator"] == "git-chglog" || gitlab["changelog-creator"] == "git-chglog" {
			t.Fatal("unexpected renderer override")
		}

		return
	}
	files := map[string]string{}
	in.stageReleaseFiles(t, "gitlab", files)
	if gitlab["changelog-creator"] != "git-chglog" || forgejo["changelog-creator"] != "git-chglog" ||
		files[".chglog/release.tpl"] == "" {
		t.Fatal("expected git-chglog and its template")
	}
	for _, key := range []string{"changelog-config", "commit-body-config"} {
		if forgejo[key] != gitlab[key] || files[forgejo[key]] == "" {
			t.Fatalf("missing shared %s", key)
		}
	}
}

func (in releaseInputs) gitlab(repo live.Repo, allowed string) string {
	project := repo.Owner + "/" + repo.Name
	tags := labelsJSON(in.layer.RunnerTags)
	checks, build := "git diff --exit-code", "bash .forge-ci/build-release.sh"
	if in.kind == "base" || in.external {
		checks, build = "bash .gitlab/check-release.sh", "bash .gitlab/build-release.sh"
	}
	component := cmp.Or(in.releaseComponent, in.layer.Host+"/"+in.layer.OwnerRepo+"/release@"+in.layer.SHA)
	policy := fmt.Sprintf(`include:
  - component: %s
    inputs:
      forge-ci-repository: %s
      consumer-project: %s
      server-url: %s
      registry: %s
      job-image: %s
      signer-image: %s
      publication-project: %s
      publication-image-repository: %s/%s/%s
      cosign-public-key-sha256: %s
      release-git-url: %s/%s.git
      release-git-host-key-fingerprint: %s
      release-request-allowed-signers: |
        %s
      bot-name: Forge CI E2E
      bot-email: forge-ci-e2e@example.invalid
      sign-distro-packages: false
      runner-tags: %s
      signer-runner-tags: %s
      build-runner-tags-linux-amd64: %s
      build-runner-tags-linux-arm64: []
      checks: [%q]
      build: [%q]
`, component, in.layer.OwnerRepo, project, in.layer.WebBaseURL,
		in.registry, cmp.Or(in.jobImage, in.image), in.signer, in.publication, in.registry, in.publication, repo.Name,
		in.keyHash, in.layer.SSHBaseURL, project, in.layer.SSHHostKeyFingerprint, strings.TrimSpace(allowed), tags, tags, labelsJSON(in.buildTags), checks, build)
	if in.keepLatest {
		policy += "      release-asset-retention: '1'\n"
	}
	if in.kind == "base" {
		return policy + "      base-stages: base tools+debug:base\n      base-plan: bash base-plan.sh\n      image-builder: kaniko\n      builder-job-image: " + in.builder + "\n      release-platforms: linux/amd64\n"
	}
	family := map[string]string{"go": "go", "container": "go", "maven": "java", "npm": "node", "cargo": "rust"}[in.kind]
	policy += "      runtime-image-" + family + ": " + in.image + "\n"
	if in.kind == "cargo" {
		policy += "      cargo-lock-offline: true\n"
	}
	if in.useChglog() {
		policy += chglogInputs
	}
	if in.kind == "container" {
		builder := "kaniko"
		if in.buildah != nil {
			builder = "buildah"
		}
		policy += "      release-images: true\n      image-builder: " + builder + "\n      builder-job-image: " + in.builder + "\n      release-platforms: linux/amd64\n      artifacts-config: .forge-ci/artifacts.yml\n"
	}

	return policy
}

// Exercise the collection job in a new workspace: the family toolchains
// and their build directories are not available after the artifact transfer.
func TestOfflineReleaseFileCollection(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	for kind, asset := range map[string]string{
		"go": "e2e-go-cli", "cargo": "e2e-cargo-cli", "maven": "lib.jar", "npm": "app.tgz",
	} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Symlink(cli, filepath.Join(dir, "forge-ci")); err != nil {
				t.Fatal(err)
			}
			overlays, err := live.RenderWorkflowOverlays(live.WorkflowSpec{
				Forge: "gitlab", LayerRepo: "lab/layer", EngineRef: "HEAD", ProjectType: kind, ArtifactName: "demo",
			})
			if err != nil {
				t.Fatal(err)
			}
			const config = ".forge-ci/artifacts.yml"
			files := map[string]string{
				config: overlays[config], "dist/bin/" + asset: "payload",
				"dist/build.cdx.json": `{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[]}`,
			}
			if kind == "cargo" {
				files["Cargo.toml"] = "[package]\n"
				files["CHANGELOG.md"] = "## [0.1.0]\n\n- Release fixture\n"
			}
			for path, body := range files {
				dst := filepath.Join(dir, path)
				if err = os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(dst, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, cmd := range []*exec.Cmd{
				exec.CommandContext(workContext(t), "bash", fixturePath(t, "file-release/build-release.sh")),
				// #nosec G702 -- operator-supplied test binary with fixed arguments.
				exec.CommandContext(workContext(t), cli, "release", "files", "validate", "--unsigned", "--artifacts-config", config),
			} {
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "RELEASE_TAG=" + releaseTag,
					"RELEASE_SHA=" + strings.Repeat("a", 40), "CI_PROJECT_PATH=lab/demo"}
				if out, runErr := cmd.CombinedOutput(); runErr != nil {
					t.Fatalf("%s: %v: %s", cmd.Path, runErr, out)
				}
			}
		})
	}
}

func provisionRelease(ctx context.Context, t *testing.T, driver live.ForgeDriver, repo live.Repo, kind string) {
	t.Helper()
	provision := requiredEnv(t, "PROVISION_RELEASE")
	if !filepath.IsAbs(provision) {
		t.Fatal("release provisioner must be an absolute path")
	}
	// #nosec G702 -- operator-selected executable, absolute path and no shell.
	cmd := exec.CommandContext(ctx, provision, driver.Name(), repo.Owner+"/"+repo.Name, strconv.FormatInt(repo.ID, 10), repo.PublicationProject, kind)
	cmd.Env = append(os.Environ(), "LAB_ENDPOINTS="+string(endpointOf(t, driver).Name))
	if kind == npmPrepare || kind == npmRecover {
		sha := requiredEnv(t, "STAGED_COMMIT")
		out, err := cmd.Output()
		if err != nil || !approvedNPMStage(out, kind, repo.ID, sha) {
			t.Fatalf("missing independent %s approval for repository %d at %s", kind, repo.ID, sha)
		}

		return
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("provision release: %v", err)
	}
}

func fileReleaseFixture(kind string) bool {
	return slices.Contains([]string{"go", "cargo", "npm", "maven"}, kind)
}

func imageReleaseFixture(kind string) bool {
	return kind == "container" || kind == "base"
}

func forgejoReleaseFixture(kind string) bool {
	return fileReleaseFixture(kind) || kind == "base"
}

func disposableReleaseKeys(t *testing.T, d live.ForgeDriver, kind string) (*live.SSHSigner, string, string) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_"+strings.ToUpper(d.Name())+"_EPHEMERAL_RELEASE") != "1" {
		return nil, "", ""
	}
	gitlab := d.Name() == "gitlab" && (fileReleaseFixture(kind) || imageReleaseFixture(kind))
	forgejo := d.Name() == "forgejo" && forgejoReleaseFixture(kind)
	if (!gitlab && !forgejo) || os.Getenv("FORGE_CI_E2E_PROVISION_RELEASE") != "" {
		t.Fatal("ephemeral release requires a supported internal fixture and no external provisioner")
	}
	if forgejo && (kind == "maven" || kind == "base") {
		requiredEnv(t, "PACKAGE_PUBLISHER")
	}
	bot, err := live.GenerateSSHSigner("forge-ci-e2e@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	key, password := disposableCosignKey(t)

	return bot, key, password
}

func disposableCosignKey(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	password := rand.Text()
	cmd := exec.CommandContext(workContext(t), "cosign", "generate-key-pair")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "COSIGN_PASSWORD=" + password}
	if err := cmd.Run(); err != nil {
		t.Fatalf("generate disposable release key: %v", err)
	}
	t.Setenv("FORGE_CI_E2E_COSIGN_PUBLIC_KEY_FILE", filepath.Join(dir, "cosign.pub"))

	return string(readFixtureBytes(t, filepath.Join(dir, "cosign.key"))), password
}

type releaseSetup func(context.Context, *testing.T, live.ForgeDriver, *live.Repo)

type releaseKeys struct {
	bot                         *live.SSHSigner
	public, encrypted, password string
}

func (in releaseInputs) setupGitLab(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo *live.Repo, allowed string, keys releaseKeys) {
	t.Helper()
	imageRelease := keys.bot != nil && imageReleaseFixture(in.kind)
	if in.buildah != nil {
		if !imageRelease || in.buildah.runner != 0 {
			t.Fatal("Buildah requires a fresh disposable image release")
		}
		id, err := gl.ProjectBuildahRunner(ctx, *repo)
		if err != nil {
			t.Fatal(err)
		}
		in.buildah.runner = id
		in.builder = buildahJobImage(ctx, t, gl, *repo)
		t.Logf("Buildah release image=%s expected runner=%d", in.builder, id)
	} else if imageRelease {
		in.builder = releaseBuilder(ctx, t, gl, *repo, in)
	}
	publication := in.pinGitLabPolicy(ctx, t, gl, repo, allowed)
	if keys.bot == nil {
		provisionRelease(ctx, t, gl, *repo, in.provisionKind())
		if in.privateParent {
			preparePrivateParent(ctx, t, gl, *repo, publication)
		}

		return
	}
	private := imageRelease || in.linkedPublisher != nil && in.linkedPublisher.private
	gl.ProvisionFileRelease(ctx, t, *repo, private, keys.bot, keys.public, keys.encrypted, keys.password)
	if !imageRelease {
		return
	}
	gl.ProvisionImageRelease(ctx, t, *repo, publication)
	if in.privateParent {
		preparePrivateParent(ctx, t, gl, *repo, publication)

		return
	}
	if in.kind == "base" {
		_, parent := gl.ProvisionParentReader(ctx, t, *repo, publication)
		clear(parent)
	}
	user, reader := gl.PublicationReader(ctx, t, *repo, publication)
	defer clear(reader)
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	registryLogin(ctx, t, in.registry, user, reader)
}

func (in releaseInputs) provisionKind() string {
	if in.external && in.kind == "npm" && in.npmRecovery {
		return npmPrepare
	}
	if in.external {
		return "external-" + in.kind
	}

	return in.kind
}

func (in releaseInputs) pinGitLabPolicy(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo *live.Repo, allowed string) live.Repo {
	t.Helper()
	var publication live.Repo
	if in.publicationRepo != nil {
		publication = *in.publicationRepo
	} else {
		publication = auxRepo(ctx, t, gl, "publication")
	}
	in.publication = publication.Owner + "/" + publication.Name
	repo.PublicationProject = in.publication
	repo.PublicationID = publication.ID
	policy := auxRepo(ctx, t, gl, "policy")
	body := in.gitlab(*repo, allowed)
	if imageReleaseFixture(in.kind) {
		body += scanJobInputs(t)
	}
	body += in.rendererInput(ctx, t, gl)
	if in.reviewPolicy != "" {
		body = in.lifecyclePolicy(ctx, t, gl, *repo, body)
	}
	sha, err := gl.PushTree(ctx, policy, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{"policy.yml": body}})
	if err != nil {
		t.Fatal(err)
	}
	if err := gl.PinReleasePolicy(ctx, *repo, policy, sha); err != nil {
		t.Fatal(err)
	}
	t.Logf("release policy=%s/%s@%s", policy.Owner, policy.Name, sha)

	return publication
}

func (in releaseInputs) rendererInput(ctx context.Context, t *testing.T, d live.ForgeDriver) string {
	t.Helper()
	renderer, prefix := "git-cliff", "GIT_CLIFF"
	if in.useChglog() {
		renderer, prefix = "git-chglog", "GIT_CHGLOG"
	}
	archive := os.Getenv("FORGE_CI_E2E_" + prefix + "_ARCHIVE")
	if archive == "" {
		return ""
	}
	pins := readLayerFile(ctx, t, in.layer, ".forgejo/actions/generate-changelog/versions.env")
	version := regexp.MustCompile(`(?m)^` + prefix + `_VERSION="([0-9]+\.[0-9]+\.[0-9]+)"$`).FindStringSubmatch(pins)
	digest := regexp.MustCompile(`(?m)^` + prefix + `_LINUX_X64_SHA256="([a-f0-9]{64})"$`).FindStringSubmatch(pins)
	if len(version) != 2 || len(digest) != 2 || !filepath.IsAbs(archive) {
		t.Fatalf("expected pinned %s and absolute archive path", renderer)
	}
	data := readFixtureBytes(t, archive)
	if gl, ok := d.(*live.GitLabDriver); ok {
		base, err := gl.MirrorRenderer(ctx, in.layer, renderer, version[1], digest[1], data)
		if err != nil {
			t.Fatal(err)
		}

		return "      changelog-renderer-base-url: " + base + "\n"
	}
	// Forgejo packages belong to the owner, not the scratch repo.
	// Serve the archive at an immutable Git revision instead.
	file, err := live.RendererArchive(renderer, version[1], digest[1], data)
	if err != nil {
		t.Fatal(err)
	}
	repo := live.NewScratchRepo(ctx, t, d, "renderer", live.RepoOpts{})
	sha, err := d.PushTree(ctx, repo, t.TempDir(), live.Trigger{
		Kind: live.TriggerPush, Overlays: map[string]string{"v" + version[1] + "/" + file: string(data)},
	})
	if err != nil {
		t.Fatal(err)
	}

	return fmt.Sprintf("      changelog-renderer-base-url: %s/%s/%s/raw/commit/%s\n", in.layer.WebBaseURL, repo.Owner, repo.Name, sha)
}

func setupRelease(t *testing.T, d live.ForgeDriver, kind, artifact string, files map[string]string) (releaseSetup, *live.SSHSigner) {
	t.Helper()

	return prepareRelease(t, d, kind, artifact, files, releaseOptions{})
}

func prepareRelease(t *testing.T, d live.ForgeDriver, kind, artifact string, files map[string]string, options releaseOptions) (releaseSetup, *live.SSHSigner) {
	t.Helper()
	setup, keys := prepareReleaseWithKeys(t, d, kind, artifact, files, options)

	return setup, keys.bot
}

func prepareReleaseWithKeys(t *testing.T, d live.ForgeDriver, kind, artifact string, files map[string]string, options releaseOptions) (releaseSetup, releaseKeys) {
	t.Helper()
	if options.buildah != nil && !options.allowBuildah(d.Name(), kind, artifact) {
		t.Fatal("Buildah requires LAB_ENDPOINTS=gitlab and a disposable release-service fixture without external provisioning")
	}
	layer := publishedLayerFor(t, suite.session, d)
	ep := endpointOf(t, d)
	if layer.RunnerTags == nil || layer.SSHHostKeyFingerprint == "" || layer.SSHBaseURL == "" {
		t.Fatalf("missing release runner or trusted SSH route for %s", ep.Name)
	}
	if options.external && (os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "" || os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE") != "") {
		t.Fatal("external consumers require independent release provisioning")
	}
	bot, encrypted, password := disposableReleaseKeys(t, d, kind)
	pub, err := os.ReadFile(requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE"))
	if err != nil || len(pub) == 0 {
		t.Fatalf("read public key: %v", err)
	}
	in := releaseInputs{layer: layer, kind: kind, artifact: artifact, keyHash: fmt.Sprintf("%x", sha256.Sum256(pub)), signer: pinnedImage(t, "SIGNER_IMAGE")}
	in.releaseOptions = options
	if kind != "base" || d.Name() == "gitlab" {
		in.image = pinnedImage(t, strings.ToUpper(kind)+"_IMAGE")
	}
	in.stageReleaseFiles(t, d.Name(), files)
	if in.buildah != nil {
		in.buildTags = live.ReleaseBuildahTags(ep)
		if ep.Name != "gitlab" || len(in.buildTags) == 0 {
			t.Fatal("requires a distinct exclusive tagged GitLab linux/amd64 privileged pool")
		}
	} else {
		in.buildTags = live.BuildTags(ep, kind)
		if (d.Name() == "gitlab" || kind == "base") && len(in.buildTags) == 0 {
			t.Fatal("release requires a tagged restricted amd64 build pool")
		}
		if kind == "base" || kind == "container" && d.Name() == "gitlab" {
			in.builder = pinnedImage(t, "KANIKO_IMAGE")
		}
	}
	if fj, ok := d.(*live.ForgejoDriver); ok {
		if kind == "base" {
			in.prepareForgejoBaseImages(t, fj, bot != nil)
		}
		in.renderer = in.rendererInput(workContext(t), t, fj)
		files[".forgejo/workflows/release-workflow.yml"] = in.forgejo(t, files)
	} else {
		delete(files, ".gitlab-ci.yml")
		if os.Getenv("FORGE_CI_E2E_RELEASE_JOB_IMAGE") != "" {
			in.jobImage = pinnedImage(t, "RELEASE_JOB_IMAGE")
		}
		if ep.OCIRegistry == nil {
			t.Fatal("GitLab release requires a registry")
		}
		in.registry = strings.TrimPrefix(strings.TrimRight(ep.OCIRegistry.BaseURL, "/"), "https://")
	}
	if d.Name() == "forgejo" && bot != nil {
		const workflow = ".forgejo/workflows/release-workflow.yml"
		files[workflow] = in.disposableForgejoWorkflow(t, files[workflow])
	}

	keys := releaseKeys{bot: bot, public: string(pub), encrypted: encrypted, password: password}

	return func(ctx context.Context, t *testing.T, driver live.ForgeDriver, repo *live.Repo) {
		t.Helper()
		switch provider := driver.(type) {
		case *live.GitLabDriver:
			in.setupGitLab(ctx, t, provider, repo, files[".forge-ci/allowed_signers"], keys)
		case *live.ForgejoDriver:
			in.setupForgejo(ctx, t, provider, *repo, keys, ep)
		default:
			t.Fatal("unsupported lab release provider")
		}
	}, keys
}

func (options releaseOptions) allowBuildah(provider, kind, artifact string) bool {
	return options.buildah != nil && provider == "gitlab" && os.Getenv("LAB_ENDPOINTS") == "gitlab" &&
		os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") == "1" && os.Getenv("FORGE_CI_E2E_PROVISION_RELEASE") == "" &&
		kind == "container" && artifact == "e2e-release-service" && options == (releaseOptions{buildah: options.buildah})
}

func (in *releaseInputs) prepareForgejoBaseImages(t *testing.T, fj *live.ForgejoDriver, disposable bool) {
	t.Helper()
	if disposable || os.Getenv("FORGE_CI_E2E_IMAGE_PUBLISH_IMAGE") != "" {
		in.jobImage = pinnedImage(t, "IMAGE_PUBLISH_IMAGE")
		if !strings.HasPrefix(in.jobImage, registryHost(t, fj)+"/") {
			t.Fatal("base publication image must be on the selected lab registry")
		}
	}
	in.builder = publishKanikoJob(t, fj, in.layer, in.builder)
}

// Forgejo resolves the job token in the executing job, not the caller.
func (in releaseInputs) disposableForgejoWorkflow(t *testing.T, body string) string {
	t.Helper()
	binding := "      RELEASE_TOKEN: ${{ secrets.RELEASE_TOKEN }}\n"
	if in.kind == "base" {
		// Only the two image lifecycle calls publish packages. The release
		// jobs prepare Git history and publish the signed inventory file.
		binding += "      RELEASE_REGISTRY_TOKEN: ${{ secrets.RELEASE_REGISTRY_TOKEN }}\n"
	}
	const prepare = "      release-git-url:"
	const publish = "      release-request-sha:"
	const source = "      release-token-source: job\n"
	if strings.Count(body, binding) != 2 || strings.Count(body, prepare) != 1 || strings.Count(body, publish) != 1 {
		t.Fatal("expected explicit release token bindings for prepare and publish")
	}
	if in.kind == "maven" {
		body = disposableMavenWorkflow(t, body, in.image)
	}

	return strings.NewReplacer(binding, "", prepare, source+prepare, publish, source+publish).Replace(body)
}

func (in releaseInputs) setupForgejo(ctx context.Context, t *testing.T, driver *live.ForgejoDriver, repo live.Repo, keys releaseKeys, ep labcontract.Endpoint) {
	t.Helper()
	if keys.bot == nil {
		provisionRelease(ctx, t, driver, repo, in.provisionKind())
	} else if err := driver.ProvisionReleaseKeys(ctx, repo, keys.bot, keys.encrypted, keys.password); err != nil {
		t.Fatal(err)
	} else if in.kind == "maven" {
		if _, err := driver.ConfigurePackagePublisher(ctx, repo, requiredEnv(t, "PACKAGE_PUBLISHER"), "MAVEN_PACKAGE_TOKEN"); err != nil {
			t.Fatal(err)
		}
	}
	kind := in.kind
	vars := forgejoReleaseVars(in.layer, repo, keys.public)
	if kind == "base" {
		vars["BASE_IMAGE_REPOSITORY"] = baseRepository(t, driver, repo)
		vars["CI_RUNNER_LABEL_CONTAINER"] = labelsJSON(in.buildTags)
		vars["CI_IMAGE_BUILDER"] = "kaniko"
		vars["CI_IMAGE_BUILDER_JOB_IMAGE"] = in.builder
	}
	if kind == "container" {
		arm, ok := ep.Runners.Ordinary(labcontract.LinuxARM64)
		if !ok {
			t.Fatal("multi-arch release requires arm64")
		}
		labels := labelsJSON(arm.Tags)
		vars["CI_RUNNER_LABEL_ARM64"] = labels
		vars["RELEASE_PLATFORMS"] = "linux/amd64,linux/arm64"
	}
	if err := driver.ConfigureAuth(ctx, repo, nil, vars); err != nil {
		t.Fatal(err)
	}
}

func forgejoReleaseVars(layer live.PublishedLayer, repo live.Repo, public string) map[string]string {
	return map[string]string{
		"CI_RUNNER_LABEL":                  labelsJSON(layer.RunnerTags),
		"COSIGN_PUBLIC_KEY":                public,
		"RELEASE_GIT_HOST_KEY_FINGERPRINT": layer.SSHHostKeyFingerprint,
		"RELEASE_GIT_URL":                  layer.SSHBaseURL + "/" + repo.Owner + "/" + repo.Name + ".git",
	}
}

func (in releaseInputs) stageReleaseFiles(t *testing.T, provider string, files map[string]string) {
	t.Helper()
	if in.useChglog() {
		for _, file := range []string{"config.yml", "release.tpl"} {
			files[".chglog/"+file] = string(readFixtureBytes(t, fixturePath(t, "cargo-cli/.chglog/"+file)))
		}
	} else {
		for _, file := range []string{"keepachangelog.toml", "minimal.toml"} {
			files[".forge-ci/gitcliff/"+file] = layerFile(t, in.layer, "templates/gitcliff/"+file)
		}
	}
	if in.kind == "base" {
		prepareBaseGraph(t, in.layer, files)
	} else if !in.external && (in.kind == "npm" || provider == "gitlab" && in.kind != "container") {
		files[".forge-ci/build-release.sh"] = string(readFixtureBytes(t, fixturePath(t, "file-release/build-release.sh")))
	}
}

func labelsJSON(labels []string) string {
	raw, err := json.Marshal(labels)
	if err != nil {
		panic(err)
	}

	return string(raw)
}

func auxRepo(ctx context.Context, t *testing.T, d live.ForgeDriver, label string) live.Repo {
	t.Helper()

	return live.NewScratchRepo(ctx, t, d, label, live.RepoOpts{Private: true})
}
