// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"gopkg.in/yaml.v3"
)

// TestSelf_RuntimeImages exercises the build-once / promote-many runtime-images
// publication pipeline against the configured lab endpoints.
func TestSelf_RuntimeImages(t *testing.T) {
	runRuntimeImages(t, false)
}

func TestGitLab_RuntimeRelease(t *testing.T) {
	runRuntimeImages(t, true)
}

func runRuntimeImages(t *testing.T, release bool) {
	t.Helper()
	cfg, err := live.ConfigFromEnv()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.EngineSourceDir == "" {
		t.Skip("FORGE_CI_TEST_SOURCE not set; skipping self runtime-images E2E")
	}

	session, drivers := openLabDrivers(t)

	for _, driver := range drivers {
		if release && driver.Name() != "gitlab" {
			continue
		}
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			disposable := disposableRuntime(t, driver.Name())
			if release && !disposable {
				t.Fatal("runtime release requires disposable GitLab signing")
			}
			layer := publishedLayerFor(t, session, driver)
			tree := live.ExportTree(workContext(t), t, cfg.EngineSourceDir, layer.SHA)
			if err := os.RemoveAll(filepath.Join(tree, ".forgejo", "workflows")); err != nil {
				t.Fatal(err)
			}
			var opts live.RepoOpts
			var encrypted, password string
			if disposable {
				opts = live.RepoOpts{Private: driver.Name() == "gitlab", ObjectFormat: "sha1"}
				encrypted, password = disposableCosignKey(t)
				t.Setenv("DOCKER_CONFIG", t.TempDir())
			}
			pub, err := os.ReadFile(requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE"))
			if err != nil {
				t.Fatal(err)
			}
			host := registryHost(t, driver)
			overlays := map[string]string{}
			if driver.Name() == "forgejo" {
				overlays[".forgejo/workflows/runtime.yml"] = runtimeForgejoCaller(t, layer, host, pub)
			}
			images, targets, err := runtimeRoster(layerFile(t, layer, "containers/runtime/images.json"))
			if err != nil {
				t.Fatal(err)
			}
			var builderID int64
			run := live.RunScenario(workContext(t), t, driver, live.Scenario{
				Label:      "self-runtime",
				RepoOpts:   opts,
				FixtureDir: tree,
				BeforePush: func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
					t.Helper()
					namespace := host + "/" + repo.Owner + "/" + repo.Name
					if gl, ok := d.(*live.GitLabDriver); ok {
						tags := buildahRunnerTags(t, gl)
						builderID = prepareRuntimeBuilder(ctx, t, gl, *repo, disposable)
						builder := buildahJobImage(ctx, t, gl, *repo)
						body := runtimeGitLabCaller(ctx, t, layer, host, namespace, builder, pub, tags)
						if release {
							body = runtimeTagWorkflow(ctx, t, gl, *repo, body)
						}
						overlays[".gitlab-ci.yml"] = body
						if !disposable {
							if err := gl.PublishRuntimeEngine(ctx, *repo, layer, cfg.EngineSourceDir, filepath.Join(t.TempDir(), "forge-ci")); err != nil {
								t.Fatal(err)
							}
							provisionRelease(ctx, t, d, *repo, "runtime")

							return
						}
						overlays[".gitlab-ci.yml"] = runtimeLayerPackage(t, body, layer.OwnerRepo)
						user, reader := gl.ProvisionRuntimeSigning(ctx, t, *repo, string(pub), encrypted, password)
						defer clear(reader)
						registryLogin(ctx, t, host, user, reader)

						return
					}
					fj := packageForgejoDriver(t, d)
					vars := runtimeForgejoVars(t, fj.Endpoint(), namespace, string(pub), disposable)
					guardImageNames(ctx, t, fj, *repo, runtimePackageNames(repo.Name, images))
					var secrets map[string]string
					if disposable {
						if _, err := fj.ConfigurePackagePublisher(ctx, *repo, requiredEnv(t, "PACKAGE_PUBLISHER"), "RELEASE_REGISTRY_TOKEN"); err != nil {
							t.Fatal(err)
						}
						secrets = map[string]string{"RELEASE_COSIGN_PRIVATE_KEY": encrypted, "RELEASE_COSIGN_PASSPHRASE": password}
					} else {
						provisionRelease(ctx, t, d, *repo, "runtime")
					}
					if err := d.ConfigureAuth(ctx, *repo, secrets, vars); err != nil {
						t.Fatal(err)
					}
				},
				Trigger: runtimeTrigger(t, overlays, release),
			})
			if driver.Name() == "forgejo" {
				jobs, err := packageForgejoDriver(t, driver).RuntimeJobs(workContext(t), run)
				if err != nil {
					t.Fatal(err)
				}
				if err := checkForgejoRuntimeRoutes(jobs, targets); err != nil {
					t.Fatal(err)
				}
			}
			before := verifyRuntimeImages(t, images, host, run)
			gl, ok := driver.(*live.GitLabDriver)
			if !ok {
				return
			}
			if release {
				checkRuntimeRelease(t, gl, run, builderID, targets, before)
			} else {
				retry, err := gl.RetryRuntimePromotion(workContext(t), t, run, builderID, targets)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("verified %d runtime builds on registration %d, base promotion retry %d", len(targets), builderID, retry)
			}
			if !maps.Equal(before, verifyRuntimeImages(t, images, host, run)) {
				t.Fatal("runtime promotion changed published digests")
			}
		})
	}
}

func prepareRuntimeBuilder(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo, disposable bool) int64 {
	t.Helper()
	id, err := gl.ProjectBuildahRunner(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	capacity := os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_CAPACITY")
	if capacity == "" {
		return id
	}
	if !disposable {
		t.Fatal("project capacity hook requires disposable GitLab runtime signing")
	}
	if err := provisionRuntimeCapacity(ctx, capacity, repo); err != nil {
		t.Fatalf("provision artifact capacity for project %d: %v", repo.ID, err)
	}
	t.Logf("artifact capacity provisioned for scratch project %d", repo.ID)

	return id
}

func runtimeTagWorkflow(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo, body string) string {
	t.Helper()
	if err := gl.ProtectRuntimeTags(ctx, repo); err != nil {
		t.Fatal(err)
	}
	// The initial main push seeds the repository. Only the two
	// tag pushes exercise the component's automatic mode here.
	return body + "\nworkflow:\n  rules:\n    - if: '$CI_COMMIT_TAG'\n"
}

func runtimeTrigger(t *testing.T, overlays map[string]string, release bool) live.Trigger {
	t.Helper()
	trigger := live.Trigger{Overlays: overlays, Kind: live.TriggerPush, Workflow: "runtime.yml", BaseBranch: "main", Timeout: pipelineWait()}
	if release {
		signer, err := live.GenerateSSHSigner("requester@example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		trigger.Kind, trigger.Tag, trigger.SigningKeyPEM = live.TriggerTag, "release-request/"+live.RuntimeReleaseTag, signer.PrivateKeyPEM
		trigger.Timeout -= lanetime.ReleaseWait
	}

	return trigger
}

func checkRuntimeRelease(t *testing.T, gl *live.GitLabDriver, run live.RunResult, builder int64, targets []string, signed map[name.Tag]string) {
	t.Helper()
	ctx := workContext(t)
	versions := []string{live.RuntimeReleaseTag, "v1.2", "v1"}
	for source := range signed {
		for _, version := range versions {
			requireAbsent(ctx, t, source.Tag(version).String())
		}
	}
	final, err := gl.PromoteRuntimeRelease(ctx, run, targets, builder)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("runtime release pipeline %s: %s", final.ID, final.WebURL)
	for source, digest := range signed {
		for _, version := range versions {
			tag := source.Tag(version)
			if got, err := live.ResolveOCIDigest(ctx, tag.String(), registryOptions(ctx)...); err != nil || got != digest {
				t.Fatalf("%s: expected signed digest %s, got %s: %v", tag, digest, got, err)
			}
		}
	}
}

func runtimeForgejoCaller(t *testing.T, layer live.PublishedLayer, host string, pub []byte) string {
	t.Helper()
	body := layerFile(t, layer, "examples/forgejo/self-runtime-images.yml")
	const anchor = "      signer-image:"
	if strings.Count(body, anchor) != 1 {
		t.Fatal("expected one runtime signer image input")
	}
	scan := scanJobInputs(t)
	if os.Getenv("FORGE_CI_E2E_RUNTIME_IMAGE") != "" {
		image := pinnedImage(t, "RUNTIME_IMAGE")
		if !strings.HasPrefix(image, host+"/") {
			t.Fatal("runtime publication image must be on the selected lab registry")
		}
		scan += "      publish-image: " + image + "\n"
	}

	return strings.NewReplacer(
		"  workflow_dispatch:", "  push:\n    branches: [main]",
		anchor, scan+anchor,
		"FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST", pinnedImage(t, "SIGNER_IMAGE"),
		"REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST", pinnedImage(t, "GO_IMAGE"),
		"OWNER/forge-ci", layer.OwnerRepo, "PIN_FORGE_CI_SHA", layer.SHA,
		"PIN_COSIGN_PUBLIC_KEY_SHA256", fmt.Sprintf("%x", sha256.Sum256(pub)),
	).Replace(body)
}

func runtimeGitLabCaller(ctx context.Context, t *testing.T, layer live.PublishedLayer, host, namespace, builder string, pub []byte, tags []string) string {
	t.Helper()
	body := readLayerFile(ctx, t, layer, ".gitlab/self-runtime-images.example.yml")

	return strings.NewReplacer(
		"https://gitlab.example.com", layer.WebBaseURL,
		"registry.example.com/group/forge-ci-runtime@sha256:PIN_JOB_IMAGE_DIGEST", pinnedImage(t, "RUNTIME_IMAGE"),
		"registry.example.com/group/buildah-job@sha256:PIN_BUILD_IMAGE_DIGEST", builder,
		"registry.example.com/group/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST", pinnedImage(t, "SIGNER_IMAGE"),
		"registry.example.com/group/forge-ci", namespace, "registry.example.com", host,
		"build-runner-tags-linux-amd64: [build-amd64]", "runner-tags: "+labelsJSON(append([]string{}, layer.RunnerTags...))+"\n      build-runner-tags-linux-amd64: "+labelsJSON(tags),
		"PIN_COSIGN_PUBLIC_KEY_SHA256", fmt.Sprintf("%x", sha256.Sum256(pub)),
	).Replace(body) + scanJobInputs(t) + runtimePublisherStorage
}

// Forge Lab's ordinary build container defaults to 2 GiB. Keep the extra
// layout and scan space local to publishers; Android extends this job.
const runtimePublisherStorage = `
Runtime publish:
  variables:
    KUBERNETES_EPHEMERAL_STORAGE_REQUEST: 2Gi
    KUBERNETES_EPHEMERAL_STORAGE_LIMIT: 8Gi
`

// The private mirror cannot serve an anonymous CLI download. Its scratch
// layer already publishes the identical recorded CLI on this instance.
func runtimeLayerPackage(t *testing.T, body, project string) string {
	t.Helper()
	const anchor = "    inputs:\n"
	if strings.Count(body, anchor) != 1 || project == "" {
		t.Fatal("expected one runtime include and a public scratch layer")
	}

	return strings.Replace(body, anchor, anchor+"      engine-package-project: "+project+"\n", 1)
}

func TestOfflineRuntimeForgejoCaller(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	const host = "registry.lab.invalid"
	signer := host + "/owner/signer@sha256:" + strings.Repeat("a", 64)
	scanner := host + "/owner/scanner@sha256:" + strings.Repeat("b", 64)
	t.Setenv("FORGE_CI_E2E_SIGNER_IMAGE", signer)
	t.Setenv("FORGE_CI_E2E_GO_IMAGE", host+"/owner/go@sha256:"+strings.Repeat("c", 64))
	for _, tc := range []struct{ name, image, cache, age, vuln, java string }{
		{name: "default"},
		{name: "cache", image: scanner, cache: "/opt/trivy", age: "48h"},
		{name: "mirrors", image: scanner, vuln: host + "/db/trivy:2", java: host + "/db/java:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FORGE_CI_E2E_RUNTIME_IMAGE", tc.image)
			t.Setenv("FORGE_CI_E2E_TRIVY_CACHE_DIR", tc.cache)
			t.Setenv("FORGE_CI_E2E_TRIVY_MAX_AGE", tc.age)
			t.Setenv("FORGE_CI_E2E_TRIVY_VULN_DB", tc.vuln)
			t.Setenv("FORGE_CI_E2E_TRIVY_JAVA_DB", tc.java)
			body := runtimeForgejoCaller(t, live.PublishedLayer{SHA: "HEAD", OwnerRepo: "owner/layer"}, host, []byte("public\n"))
			var caller struct {
				Jobs map[string]struct {
					With map[string]string `yaml:"with"`
				} `yaml:"jobs"`
			}
			if err := yaml.Unmarshal([]byte(body), &caller); err != nil {
				t.Fatal(err)
			}
			in := caller.Jobs["runtimes"].With
			if in["signer-image"] != signer || in["publish-image"] != tc.image ||
				in["trivy-cache-dir"] != tc.cache || in["trivy-db-max-age"] != tc.age ||
				in["trivy-db-repository"] != tc.vuln || in["trivy-java-db-repository"] != tc.java {
				t.Fatalf("unexpected runtime scanner inputs: %v", in)
			}
		})
	}
}

func TestOfflineRuntimeGitLabCaller(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	const host = "registry.lab.invalid"
	const namespace = host + "/owner/project"
	image := namespace + "/job@sha256:" + strings.Repeat("a", 64)
	t.Setenv("FORGE_CI_E2E_RUNTIME_IMAGE", image)
	t.Setenv("FORGE_CI_E2E_SIGNER_IMAGE", image)
	t.Setenv("FORGE_CI_E2E_TRIVY_CACHE_DIR", "/opt/trivy")
	t.Setenv("FORGE_CI_E2E_TRIVY_MAX_AGE", "48h")
	t.Setenv("FORGE_CI_E2E_TRIVY_VULN_DB", "")
	t.Setenv("FORGE_CI_E2E_TRIVY_JAVA_DB", "")
	builder := namespace + "/buildah-job@sha256:" + strings.Repeat("b", 64)
	body := runtimeGitLabCaller(t.Context(), t, live.PublishedLayer{SHA: "HEAD", WebBaseURL: "https://lab.invalid"}, host, namespace, builder, []byte("public\n"), []string{"privileged"})
	var caller struct {
		Include []struct {
			Inputs map[string]any `yaml:"inputs"`
		} `yaml:"include"`
		Publisher struct {
			Variables map[string]string `yaml:"variables"`
		} `yaml:"Runtime publish"`
		Variables map[string]string `yaml:"variables"`
	}
	body = runtimeLayerPackage(t, body, "owner/layer")
	if err := yaml.Unmarshal([]byte(body), &caller); err != nil || len(caller.Include) != 1 {
		t.Fatalf("invalid runtime caller: %v", err)
	}
	in := caller.Include[0].Inputs
	if caller.Publisher.Variables["KUBERNETES_EPHEMERAL_STORAGE_REQUEST"] != "2Gi" ||
		caller.Publisher.Variables["KUBERNETES_EPHEMERAL_STORAGE_LIMIT"] != "8Gi" || len(caller.Variables) != 0 {
		t.Fatal("expected a publisher-only storage override")
	}
	if in["trivy-cache-dir"] != "/opt/trivy" || in["trivy-db-max-age"] != "48h" {
		t.Fatal("runtime publisher lost the staged scanner configuration")
	}
	if in["engine-package-project"] != "owner/layer" || in["image-namespace"] != namespace || in["build-image"] != builder || in["release-platforms"] != "linux/amd64" ||
		in["cosign-public-key-sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte("public\n"))) ||
		fmt.Sprint(in["runner-tags"]) != "[]" || fmt.Sprint(in["build-runner-tags-linux-amd64"]) != "[privileged]" {
		t.Fatalf("unexpected runtime routing: %v", in)
	}
}

func runtimeRoster(roster string) ([]string, []string, error) {
	var images []struct {
		Name   string `json:"name"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(roster), &images); err != nil || len(images) == 0 {
		return nil, nil, fmt.Errorf("invalid runtime image roster: %w", live.ErrVerification)
	}
	names := make([]string, 0, len(images))
	targets := make([]string, 0, len(images))
	for _, image := range images {
		_, err := name.NewRepository("registry.invalid/"+image.Name, name.StrictValidation)
		if err != nil || strings.Contains(image.Name, "/") || image.Name == "." || image.Name == ".." || slices.Contains(names, image.Name) {
			return nil, nil, fmt.Errorf("invalid or duplicate runtime image %q: %w", image.Name, live.ErrVerification)
		}
		if image.Target == "" || slices.Contains(targets, image.Target) {
			return nil, nil, fmt.Errorf("invalid or duplicate runtime target %q: %w", image.Target, live.ErrVerification)
		}
		names = append(names, image.Name)
		targets = append(targets, image.Target)
	}

	return names, targets, nil
}

// Forgejo's owner inventory omits the registry and owner, but keeps the
// repository component of each runtime image and all its signature versions.
func runtimePackageNames(repo string, images []string) imagePackageNames {
	names := make(imagePackageNames, len(images))
	for i, image := range images {
		names[i] = strings.ToLower(repo) + "/" + image
	}

	return names
}

func TestOfflineRuntimePackageScope(t *testing.T) {
	images, targets, err := runtimeRoster(`[{"target":"base","name":"runtime-base"},{"target":"go","name":"runtime-go-1.27"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(targets, []string{"base", "go"}) {
		t.Fatalf("unexpected runtime targets: %v", targets)
	}
	names := runtimePackageNames("Scratch", images)
	if !names.matches("container", "scratch/runtime-base") || !names.matches("container", "scratch/runtime-go-1.27") ||
		names.matches("npm", "scratch/runtime-base") {
		t.Fatal("expected only container packages at both roster names")
	}
	for _, other := range []string{"scratch", "scratch/go", "scratch/runtime-base-extra", "scratch/runtime-base/child", "other/runtime-base"} {
		if names.matches("container", other) {
			t.Errorf("unrelated package %q in cleanup scope", other)
		}
	}
	for _, bad := range []string{`[]`, `[{}]`, `[{"target":"base","name":"../other"}]`, `[{"target":"base","name":"base/child"}]`,
		`[{"target":"base","name":"base"},{"target":"go","name":"base"}]`, `[{"name":"base"}]`,
		`[{"target":"base","name":"base"},{"target":"base","name":"go"}]`} {
		if _, _, err := runtimeRoster(bad); err == nil {
			t.Errorf("accepted invalid roster %s", bad)
		}
	}
}

func verifyRuntimeImages(t *testing.T, images []string, host string, result live.RunResult) map[name.Tag]string {
	t.Helper()
	ctx, repo := workContext(t), result.Repo
	digests := make(map[name.Tag]string, len(images))
	for _, image := range images {
		repository, err := name.NewRepository(host+"/"+repo.Owner+"/"+repo.Name+"/"+image, name.StrictValidation)
		if err != nil {
			t.Fatal(err)
		}
		tag := repository.Tag("sha-" + result.HeadSHA)
		digest, err := live.ResolveOCIDigest(ctx, tag.String(), registryOptions(ctx)...)
		if err != nil {
			t.Fatal(err)
		}
		if err := live.VerifyCosignImage(ctx, repository.Digest(digest).String(), requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s = %s", tag, digest)
		digests[tag] = digest
	}

	return digests
}
