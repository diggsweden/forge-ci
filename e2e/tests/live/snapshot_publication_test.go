// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"gopkg.in/yaml.v3"
)

// TestSnapshot_Release verifies snapshot image publication without
// creating or mutating final semantic release tags.
func TestSnapshot_Release(t *testing.T) {
	session, drivers := openLabDrivers(t)

	for _, driver := range drivers {
		ep := endpointOf(t, driver)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			layer := publishedLayerFor(t, session, driver)
			host := registryHost(t, driver)
			if gl, ok := driver.(*live.GitLabDriver); ok {
				gitlabSnapshot(t, gl, layer, host)

				return
			}
			fj, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Fatal("expected a lab snapshot driver")
			}
			overlays := snapshotOverlays("linux/amd64,linux/arm64")
			template := layerFile(t, layer, "examples/go-service/forgejo/release-snapshot-workflow.yml")
			arm, ok := ep.Runners.Ordinary("linux/arm64")
			if !ok {
				t.Fatal("snapshot requires arm64 runner")
			}

			vars := map[string]string{"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags), "CI_RUNNER_LABEL_ARM64": labelsJSON(arm.Tags)}
			run := live.RunScenario(workContext(t), t, driver, live.Scenario{
				Label:      "snap-ctr",
				FixtureDir: fixturePath(t, "container-app"),
				Vars:       vars,
				BeforePush: func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
					t.Helper()
					image := host + "/" + repo.Owner + "/" + repo.Name
					overlays[".forgejo/workflows/snapshot.yml"] = strings.NewReplacer("OWNER/forge-ci", layer.OwnerRepo, "PIN_FORGE_CI_SHA", layer.SHA, "REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST", pinnedImage(t, "GO_IMAGE"), "REGISTRY/OWNER/APP", image).Replace(template)
					guardImagePackages(ctx, t, fj, *repo)
					if path, set := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER"); set {
						if _, err := fj.ConfigurePackagePublisher(ctx, *repo, path, "SNAPSHOT_REGISTRY_PASSWORD"); err != nil {
							t.Fatal(err)
						}
						vars["RELEASE_REGISTRY_USER"] = repo.Owner
					} else {
						vars["RELEASE_REGISTRY_USER"] = requiredEnv(t, "REGISTRY_USERNAME")
						provisionRelease(ctx, t, d, *repo, "snapshot")
					}
				},
				Trigger: live.Trigger{
					Kind:       live.TriggerPush,
					Workflow:   "snapshot.yml",
					BaseBranch: "snapshot-check",
					Overlays:   overlays,
					Timeout:    25 * time.Minute,
				},
			})
			if err := fj.VerifySnapshotRefs(workContext(t), run, "snapshot-check"); err != nil {
				t.Fatal(err)
			}
			checkForgejoImageSnapshot(t, fj, run, run.HeadSHA)
		})
	}
}

func checkForgejoImageSnapshot(t *testing.T, fj *live.ForgejoDriver, run live.RunResult, head string) {
	t.Helper()
	ids, err := fj.RunArtifacts(workContext(t), run, "snapshot-images-plan", "snapshot-images",
		"snapshot-images-producer-"+snapshotApp, "snapshot-images-context",
		"snapshot-images-layout-"+snapshotApp+"-amd64", "snapshot-images-layout-"+snapshotApp+"-arm64",
		"snapshot-images-receipt-"+snapshotApp, "snapshot-images-evidence-"+snapshotApp)
	if err != nil {
		t.Fatal(err)
	}
	out := forgejoSnapshotArtifacts(t, fj, run, ids, head)
	receipt := forgejoSnapshotFile(t, fj, run.Repo, ids["snapshot-images-receipt-"+snapshotApp], snapshotApp+".json")
	if err = checkSnapshotReceipt(receipt, out.Receipts); err != nil {
		t.Fatal(err)
	}
	out.Bundle, err = fj.ArtifactZip(workContext(t), run.Repo, ids["snapshot-images-evidence-"+snapshotApp], 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	verifySnapshotImage(t, fj, run.Repo, head, out, []string{"linux/amd64", "linux/arm64"})
}

func TestGitLabSnapshot_MultiImage(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, _ string) {
		t.Helper()
		layer := publishedLayerFor(t, suite.session, gl)
		gitlabSnapshot(t, gl, layer, registryHost(t, gl), snapshotVariant{name: "e2e-container-worker", suffix: "-worker"})
	})
}

func gitlabSnapshot(t *testing.T, gl *live.GitLabDriver, layer live.PublishedLayer, host string, extra ...snapshotVariant) {
	t.Helper()
	build := live.BuildTags(gl.Endpoint(), "container")
	if len(build) == 0 {
		t.Fatal("snapshot image builds require a tagged amd64 pool")
	}
	ctx := workContext(t)
	repo := auxRepo(ctx, t, gl, "snapshot")
	if err := gl.RestrictJobToken(ctx, repo); err != nil {
		t.Fatal(err)
	}
	producer, builder := pinnedImage(t, "GO_IMAGE"), pinnedImage(t, "KANIKO_IMAGE")
	user, password, opts := gitlabRegistryPublisher(ctx, t, gl, repo)
	defer clear(password)
	if os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") == "1" {
		builder = gitlabSnapshotBuilder(ctx, t, layer, host+"/"+repo.Owner+"/"+repo.Name, builder, opts...)
	}
	body := requestedSnapshotPolicy(t, layer, host, repo, producer, builder, build)
	files := snapshotOverlays("linux/amd64", extra...)
	// Keep the initial pushes inert until the pinned policy is installed.
	files[".gitlab-ci.yml"] = "workflow:\n  rules:\n    - when: never\nseed:\n  script: exit 1\n"
	run, head := requestSnapshot(t, gl, repo, fixturePath(t, "container-app"), files, body, user, strings.TrimSpace(string(password)))
	jobs := make([]string, 0, 3+2*len(extra))
	jobs = append(jobs, "Snapshot: context", "Snapshot: artifact "+snapshotApp, "Snapshot: build "+snapshotApp+" amd64")
	for _, v := range extra {
		jobs = append(jobs, "Snapshot: build "+v.name+" amd64", "Snapshot: publish "+v.name)
	}
	out, err := gl.Snapshot(workContext(t), repo, run, head, "Snapshot: publish "+snapshotApp, jobs...)
	if err != nil {
		t.Fatal(err)
	}
	verifySnapshotImages(t, gl, repo, head, out, []string{"linux/amd64"}, extra, opts...)
	if err := gl.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": run.HeadSHA, "snapshot-check": head}); err != nil {
		t.Fatal(err)
	}
}

func gitlabRegistryPublisher(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo) (string, []byte, []remote.Option) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") == "1" {
		user, password := gl.ProjectPublisher(ctx, t, repo)

		return user, password, projectRegistryOptions(ctx, t, gl, user, password)
	}
	password, err := os.ReadFile(requiredEnv(t, "REGISTRY_PASSWORD_FILE"))
	if err != nil {
		t.Fatal(err)
	}

	return requiredEnv(t, "REGISTRY_USERNAME"), password, registryOptions(ctx)
}

func projectRegistryOptions(ctx context.Context, t *testing.T, gl *live.GitLabDriver, user string, password []byte) []remote.Option {
	t.Helper()
	keychain := scratchKeychain{host: registryHost(t, gl), auth: &authn.Basic{Username: user, Password: string(password)}}

	return []remote.Option{remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport), remote.WithAuthFromKeychain(keychain)}
}

func requestedSnapshotPolicy(t *testing.T, layer live.PublishedLayer, host string, repo live.Repo, producer, builder string, build []string) string {
	t.Helper()

	// CI_COMMIT_REF_NAME would also admit a tag named main.
	return snapshotPolicy(t, layer, host, repo, producer, builder, build) + `    rules:
      - if: '$CI_PIPELINE_SOURCE == "api" && $CI_COMMIT_BRANCH == "main"'
`
}

func TestOfflineSnapshotRequestedPolicy(t *testing.T) {
	layer := live.PublishedLayer{Host: "gitlab.example", OwnerRepo: "lab/forge-ci", SHA: strings.Repeat("a", 40)}
	body := requestedSnapshotPolicy(t, layer, "registry.example", live.Repo{Owner: "lab", Name: "app"}, "go", "builder", []string{"amd64"})
	var policy struct {
		Include []struct {
			Rules []map[string]string `yaml:"rules"`
		} `yaml:"include"`
	}
	if err := yaml.Unmarshal([]byte(body), &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Include) != 1 || len(policy.Include[0].Rules) != 1 ||
		policy.Include[0].Rules[0]["if"] != `$CI_PIPELINE_SOURCE == "api" && $CI_COMMIT_BRANCH == "main"` {
		t.Fatal("snapshot include must admit only API requests on main")
	}
}

func snapshotPolicy(t *testing.T, layer live.PublishedLayer, host string, repo live.Repo, producer, builder string, build []string) string {
	t.Helper()
	job := producer
	if _, set := os.LookupEnv("FORGE_CI_E2E_IMAGE_PUBLISH_IMAGE"); set {
		job = pinnedImage(t, "IMAGE_PUBLISH_IMAGE")
	}
	policy := fmt.Sprintf(`include:
  - component: %[1]s/%[2]s/snapshot-images@%[3]s
    inputs:
      branch: snapshot-check
      forge-ci-repository: %[2]s
      server-url: %[4]s
      registry: %[5]s
      image-repository: %[5]s/%[6]s/%[7]s
      job-image: %[8]s
      runtime-image-go: %[12]s
      image-builder: kaniko
      builder-job-image: %[9]s
      build-image: %[9]s
      runner-tags: %[10]s
      build-runner-tags-linux-amd64: %[11]s
      build-runner-tags-linux-arm64: []
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.WebBaseURL, host, repo.Owner, repo.Name, job, builder, labelsJSON(layer.RunnerTags), labelsJSON(build), producer)

	return policy + scanJobInputs(t)
}

func scanJobInputs(t *testing.T) string {
	t.Helper()
	scan := make(map[string]string)
	addScanInputs(t, scan)

	return fmt.Sprintf(`      trivy-cache-dir: %q
      trivy-db-max-age: %q
      trivy-db-repository: %q
      trivy-java-db-repository: %q
`, scan["TRIVY_CACHE_DIR"], scan["TRIVY_MAX_AGE"], scan["TRIVY_VULN_DB"], scan["TRIVY_JAVA_DB"])
}

func verifySnapshotImage(t *testing.T, d live.ForgeDriver, repo live.Repo, head string, out live.SnapshotArtifacts, platforms []string) {
	t.Helper()
	opts := registryOptions(workContext(t))
	if _, set := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER"); set && d.Name() == "forgejo" {
		opts = scratchRegistryOptions(workContext(t), t, d)
	}
	verifySnapshotImages(t, d, repo, head, out, platforms, nil, opts...)
}

func verifySnapshotImages(t *testing.T, d live.ForgeDriver, repo live.Repo, head string, out live.SnapshotArtifacts, platforms []string, extra []snapshotVariant, opts ...remote.Option) {
	t.Helper()
	image, err := name.NewRepository(registryHost(t, d)+"/"+repo.Owner+"/"+repo.Name, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	digests, err := checkSnapshotImages(image, head, platforms, out, extra, opts...)
	if err != nil {
		t.Fatal(err)
	}
	variants := snapshotVariants(extra...)
	for i, v := range variants {
		bundle := out.Bundle
		if len(extra) > 0 {
			bundle = out.Publishers[v.name]
		}
		t.Logf("%s:%s@%s", image, v.tag(head), digests[v.name])
		if err := v.evidence(bundle, d.Name() == "gitlab", image.Name(), head, digests[v.name], platforms, out.Receipts, i, len(variants)); err != nil {
			t.Fatalf("%s: %v", v.name, err)
		}
	}
}
