// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func transferWorkflow(t *testing.T, template string) string {
	t.Helper()
	repo, sha := requiredEnv(t, "LAYER_REPO"), requiredEnv(t, "ENGINE_REF")
	if !regexp.MustCompile(`^[\w-]+/[\w-][\w.-]*$`).MatchString(repo) || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
		t.Fatal("expected a published owner/repository and full engine commit SHA")
	}

	return strings.NewReplacer("@ENGINE@", repo, "@SHA@", sha, "@RUNTIME@", pinnedImage(t, "RUNTIME_IMAGE")).Replace(template)
}

// Qualify an already public single-platform image before handing its exact
// digest to the consumer. No package creation, visibility change or restore.
func TestGitHub_PublicSourceImageConsumerPR(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		d := openGitHubDriver(t)
		image := pinnedImage(t, "NANOLINTER_IMAGE")
		workflow := strings.ReplaceAll(transferWorkflow(t, sourceImagePR), "@IMAGE@", image)
		ref, err := name.NewDigest(image, name.StrictValidation)
		source := requiredEnv(t, "IMAGE_SOURCE")
		engine := requiredEnv(t, "LAYER_REPO")
		if err != nil || len(source) != 64 || ref.RepositoryStr() != engine+"/nanolinter-ci-go-"+source[:12] {
			t.Fatal("expected a source-addressed package below the approved engine")
		}
		id := func(key string) int64 {
			t.Helper()
			value, parseErr := strconv.ParseInt(requiredEnv(t, key), 10, 64)
			if parseErr != nil || value <= 0 {
				t.Fatalf("expected positive %s", key)
			}

			return value
		}
		owner, repo, _ := strings.Cut(engine, "/")
		producer := live.Repo{Owner: owner, Name: repo, ID: id("IMAGE_REPO_ID")}
		pkg, version := id("IMAGE_PACKAGE_ID"), id("IMAGE_VERSION_ID")
		d.CheckPublicPackage(workContext(t), t, requiredEnv(t, "GHCR_PULL_TOKEN_FILE"), producer, ref, pkg, version)
		checkPublicSourceImage(t, ref)
		t.Logf("public source repository=%d package=%d version=%d digest=%s", producer.ID, pkg, version, ref.DigestStr())

		run := live.RunScenario(workContext(t), t, d, live.Scenario{
			Label: "source-image", FixtureDir: fixturePath(t, "go-cli"),
			Trigger: live.Trigger{
				Kind: live.TriggerPR, Workflow: "lint.yml", BaseBranch: "main", Branch: "source-image",
				Timeout: 40 * time.Minute,
				Overlays: map[string]string{
					".github/workflows/lint.yml": workflow,
					"nanolinter.toml":            "[verify]\nchecks = [\"go-vet\"]\n",
				},
			},
		})
		jobs, artifacts, err := d.RunInventory(workContext(t), run)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 1 || !strings.HasSuffix(jobs[0].GetName(), " / Nanolinter") || len(artifacts) != 0 {
			t.Fatalf("unexpected lint inventory: %d jobs, %d artifacts", len(jobs), len(artifacts))
		}
		for _, step := range jobs[0].Steps {
			if step.GetName() == "Run Nanolinter quality plan" && step.GetConclusion() == "success" {
				t.Logf("consumer %s at %s ran %s in job %d", run.Repo.Name, run.HeadSHA, image, jobs[0].GetID())

				return
			}
		}
		t.Fatal("missing successful Nanolinter execution")
	})
}

func checkPublicSourceImage(t *testing.T, ref name.Digest) {
	t.Helper()
	archive := requiredEnv(t, "IMAGE_ARCHIVE")
	source, config := requiredEnv(t, "IMAGE_SOURCE"), requiredEnv(t, "IMAGE_CONFIG")
	if ref.RegistryStr() != "ghcr.io" || !filepath.IsAbs(archive) || !validHex256(source) || !validHex256(config) {
		t.Fatal("expected a GHCR digest, absolute Docker archive and full source/config hashes")
	}
	local, err := tarball.ImageFromPath(archive, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := local.ConfigName()
	if err != nil || id.Hex != config {
		t.Fatal("archive config differs from the acknowledged config")
	}
	labels, err := verifiedImageLabels(local, "amd64", source)
	if err != nil || labels["org.nanolinter.flavor"] != "go" {
		t.Fatal("expected the source-pinned linux/amd64 Go flavor")
	}
	served, err := remote.Image(ref, remote.WithContext(workContext(t)), remote.WithAuth(authn.Anonymous))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := served.Digest()
	if err != nil || digest.String() != ref.DigestStr() {
		t.Fatal("expected a single-platform manifest pinned directly by digest")
	}
	manifest, err := served.Manifest()
	if err != nil || len(manifest.Layers) == 0 {
		t.Fatal("anonymous manifest has no readable layer inventory")
	}
	expected := id
	if manifest.Config.Digest != id {
		// The historical GHCR mirror linked its nested package to the
		// engine repository. Reproduce only that metadata change locally.
		parts := strings.Split(ref.RepositoryStr(), "/")
		if len(parts) != 3 || parts[2] != "nanolinter-ci-go-"+source[:12] {
			t.Fatal("unexpected config change outside a source mirror")
		}
		cfg, configErr := local.ConfigFile()
		if configErr != nil {
			t.Fatal(configErr)
		}
		cfg.Config.Labels["org.nanolinter.upstream-source"] = labels["org.opencontainers.image.source"]
		cfg.Config.Labels["org.opencontainers.image.source"] = "https://github.com/" + parts[0] + "/" + parts[1]
		mirror, configErr := mutate.ConfigFile(local, cfg)
		if configErr != nil {
			t.Fatal(configErr)
		}
		expected, err = mirror.ConfigName()
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := served.RawConfigFile()
	if err != nil || manifest.Config.Digest != expected || reviewHash(raw) != expected.Hex {
		t.Fatal("anonymous image config differs from the admitted source")
	}
	layers, err := local.Layers()
	if err != nil || len(layers) != len(manifest.Layers) {
		t.Fatal("archive and anonymous manifest layer counts differ")
	}
	for i, layer := range layers {
		hash, err := layer.Digest()
		if err != nil || hash != manifest.Layers[i].Digest {
			t.Fatalf("anonymous manifest differs from archive at layer %d", i)
		}
	}
	t.Logf("anonymous manifest %s source=%s config=%s layers=%d", digest, source, id, len(layers))
}

const sourceImagePR = `name: Source image consumer
on: [pull_request]
permissions:
  contents: read
jobs:
  lint:
    uses: @ENGINE@/.github/workflows/lint-nanolinter.yml@@SHA@
    with:
      runtime-image: '@RUNTIME@'
      nanolinter-image: '@IMAGE@'
      upload-sarif: false
      enforce-lint: true
`

// This trusted projection exercises anonymous transport, not producer trust.
const publicParent = "docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"

func TestGitHub_PublicParentPull(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		d := openGitHubDriver(t)
		workflow := strings.ReplaceAll(transferWorkflow(t, parentPullWorkflow), "@PARENT@", publicParent)
		run := live.RunScenario(workContext(t), t, d, live.Scenario{
			Label: "parent-pull", FixtureDir: t.TempDir(),
			Trigger: live.Trigger{
				Kind: live.TriggerPush, Workflow: "parent.yml", Timeout: 20 * time.Minute,
				Overlays: map[string]string{".github/workflows/parent.yml": workflow},
			},
		})
		jobs, artifacts, err := d.RunInventory(workContext(t), run)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 1 || jobs[0].GetName() != "pull" || len(artifacts) != 1 ||
			artifacts[0].GetName() != "parent-pull-evidence" || artifacts[0].GetSizeInBytes() > 1<<20 {
			t.Fatalf("unexpected parent inventory: %d jobs, %d artifacts", len(jobs), len(artifacts))
		}
		body, err := d.GitHubArtifact(workContext(t), run, artifacts[0])
		if err != nil {
			t.Fatal(err)
		}
		checkParentPull(t, body, run.HeadSHA, publicParent)
	})
}

func checkParentPull(t *testing.T, body []byte, head, parent string) {
	t.Helper()
	files, err := live.ReadArtifactZip(body, "", map[string]int64{
		"inputs.json": 4096, "refusal.txt": 16384, "PARENT_IMAGE/oci-layout": 1024,
		"PARENT_IMAGE/index.json": 65536, "PARENT_IMAGE/forge-ci-source-manifest.json": 1 << 19,
	}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["refusal.txt"]), "planned digest-pinned parent does not match parent-base-json") {
		t.Fatal("mismatched parent projection did not produce the expected refusal")
	}
	var inputs struct {
		Parents   map[string]string `json:"parents"`
		SourceSHA string            `json:"sourceSHA"`
		Arch      string            `json:"arch"`
	}
	if json.Unmarshal(files["inputs.json"], &inputs) != nil || inputs.SourceSHA != head || inputs.Arch != "amd64" ||
		!maps.Equal(inputs.Parents, map[string]string{"PARENT_IMAGE": parent}) {
		t.Fatal("parent receipt differs from the pushed commit or requested input")
	}
	var layout struct {
		ImageLayoutVersion string `json:"imageLayoutVersion"`
	}
	var index, source v1.IndexManifest
	raw := files["PARENT_IMAGE/forge-ci-source-manifest.json"]
	if json.Unmarshal(files["PARENT_IMAGE/oci-layout"], &layout) != nil || layout.ImageLayoutVersion != "1.0.0" ||
		json.Unmarshal(files["PARENT_IMAGE/index.json"], &index) != nil || len(index.Manifests) != 1 ||
		!strings.HasSuffix(parent, "@sha256:"+reviewHash(raw)) || json.Unmarshal(raw, &source) != nil {
		t.Fatal("invalid OCI layout or source index digest")
	}
	for _, child := range source.Manifests {
		if child.Platform != nil && child.Platform.OS == "linux" && child.Platform.Architecture == "amd64" &&
			child.Digest == index.Manifests[0].Digest {
			t.Logf("parent %s selected %s at %s", parent, child.Digest, head)

			return
		}
	}
	t.Fatal("layout is not the linux/amd64 child of the pinned parent")
}

func TestGitHub_PrivateParentPull(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		for _, mode := range []string{"pull", "restore"} {
			t.Run(liveCase(t, mode), func(t *testing.T) {
				privateParentPull(t, mode == "restore")
			})
		}
	})
}

func privateParentPull(t *testing.T, restore bool) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_GHCR_SCRATCH") != "1" || restore && os.Getenv("FORGE_CI_E2E_GHCR_RESTORE") != "1" {
		t.Skip("requires disposable GHCR publication and selected lifecycle admission")
	}
	ctx := workContext(t)
	d := openGitHubDriver(t)
	repo := live.NewScratchRepo(ctx, t, d, "parent", live.RepoOpts{Private: true})
	pkg := d.GuardPrivatePackage(ctx, t, repo, requiredEnv(t, "GHCR_CONTROLLER_FILE"), restore)
	image := "ghcr.io/" + repo.Owner + "/" + repo.Name
	workflow := strings.NewReplacer(
		"name: Public parent pull", "name: Private parent pull",
		"  pull:\n", privateParentSeed+"  pull:\n    needs: seed\n    permissions: {contents: read, packages: read}\n",
		"@PARENT@", image+"@${{ needs.seed.outputs.digest }}",
		"          inputs-dir: pulled", "          inputs-dir: pulled\n          parent-registry-repository: "+image+`
          parent-registry-username: ${{ github.actor }}
          parent-registry-read-token: ${{ github.token }}`,
	).Replace(transferWorkflow(t, parentPullWorkflow))
	trigger := live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "parent.yml",
		Overlays: map[string]string{".github/workflows/parent.yml": workflow, "marker": repo.Name + "\n",
			"Dockerfile": "FROM scratch\nCOPY marker /marker\n"}}
	head, err := d.PushTree(ctx, repo, t.TempDir(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	run := lifecycleRun(t, d, repo, head, trigger)
	jobs, artifacts, err := d.RunInventory(ctx, run)
	if err != nil || len(jobs) != 2 || len(artifacts) != 1 || artifacts[0].GetName() != "parent-pull-evidence" ||
		artifacts[0].GetSizeInBytes() > 1<<20 {
		t.Fatalf("expected seed, pull and one parent archive: %v", err)
	}
	names := map[string]bool{jobs[0].GetName(): true, jobs[1].GetName(): true}
	if !names["seed"] || !names["pull"] {
		t.Fatal("expected separate publication and pull jobs")
	}
	id, err := pkg.Confirm(ctx)
	if err != nil {
		t.Fatal(err)
	}
	index, err := pkg.Manifest(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.NewDigest(image+"@sha256:"+reviewHash(index), name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	requireAnonymousGHCRDenial(t, ref)
	body, err := d.GitHubPrivateArtifact(ctx, run, artifacts[0])
	if err != nil {
		t.Fatal(err)
	}
	checkParentPull(t, body, head, ref.Name())
	t.Logf("private package=%d repository=%d run=%s index=%s", id, repo.ID, run.ID, ref)
	if restore {
		if err := pkg.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		again, err := pkg.Manifest(ctx, "parent")
		if err != nil || !bytes.Equal(again, index) {
			t.Fatal("restored parent tag did not serve the original index")
		}
		requireAnonymousGHCRDenial(t, ref)
	}
}

func requireAnonymousGHCRDenial(t *testing.T, ref name.Digest) {
	t.Helper()
	_, err := remote.Head(ref, remote.WithContext(workContext(t)), remote.WithAuth(authn.Anonymous))
	var denied *transport.Error
	if !errors.As(err, &denied) || denied.StatusCode != http.StatusUnauthorized && denied.StatusCode != http.StatusForbidden && denied.StatusCode != http.StatusNotFound {
		t.Fatal("expected anonymous refusal for the authenticated image")
	}
}

const privateParentSeed = `  seed:
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    permissions: {contents: read, packages: write}
    outputs:
      digest: ${{ steps.seed.outputs.digest }}
    steps:
      - uses: actions/checkout@df4cb1c069e1874edd31b4311f1884172cec0e10
        with:
          persist-credentials: false
      - id: seed
        shell: bash
        env:
          PACKAGE_TOKEN: ${{ github.token }}
        run: |
          set -euo pipefail
          export DOCKER_CONFIG="$(mktemp -d)"
          trap 'rm -rf "$DOCKER_CONFIG"' EXIT
          printf '%s' "$PACKAGE_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
          unset PACKAGE_TOKEN
          docker buildx create --use
          docker buildx build --push --platform linux/amd64,linux/arm64 --provenance=false \
            --label "org.opencontainers.image.source=https://github.com/$GITHUB_REPOSITORY" \
            --metadata-file "$RUNNER_TEMP/parent.json" -t "ghcr.io/$GITHUB_REPOSITORY:parent" .
          jq -er '."containerimage.digest" | select(test("^sha256:[a-f0-9]{64}$")) | "digest="+.' \
            "$RUNNER_TEMP/parent.json" >> "$GITHUB_OUTPUT"
`

const parentPullWorkflow = `name: Public parent pull
on: [push]
permissions:
  contents: read
jobs:
  pull:
    runs-on: ubuntu-24.04
    timeout-minutes: 15
    env:
      BUILD: '{"name":"child","arch":"amd64","platform":"linux/amd64","build-args":"PARENT_IMAGE=@PARENT@","registry-inputs":{"PARENT_IMAGE":"@PARENT@"}}'
      PROJECTION: '{"ref":"@PARENT@","input_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}'
    steps:
      - uses: actions/checkout@df4cb1c069e1874edd31b4311f1884172cec0e10
        with:
          repository: '@ENGINE@'
          ref: '@SHA@'
          path: _forge_ci_bootstrap
          persist-credentials: false
      - uses: ./_forge_ci_bootstrap/.github/actions/consume-canonical-cli
        with:
          forge-ci-repository: '@ENGINE@'
          forge-ci-sha: '@SHA@'
          runtime-image: '@RUNTIME@'
          tool-profile: host
      - uses: ./_forge_ci_bootstrap/.github/actions/fetch-parent-image
        with:
          engine: forge-ci
          build-json: ${{ env.BUILD }}
          parent-base-json: ${{ env.PROJECTION }}
          release-sha: ${{ github.sha }}
          inputs-dir: pulled
      - name: Reject a different projected digest before writing inputs
        shell: bash
        run: |
          set -euo pipefail
          wrong=$(jq -c '.ref |= sub("sha256:[0-9a-f]+$"; "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")' <<< "$PROJECTION")
          if forge-ci container release-images fetch-inputs --build-json "$BUILD" --parent-base-json "$wrong" \
              --release-sha "$GITHUB_SHA" --inputs-dir refused > pulled/refusal.txt 2>&1; then
            exit 1
          fi
          test ! -e refused && test ! -L refused
      - uses: actions/upload-artifact@043fb46d1a93c77aae656e7c1c64a875d1fc6a0a
        with:
          name: parent-pull-evidence
          path: |
            pulled/inputs.json
            pulled/refusal.txt
            pulled/PARENT_IMAGE/oci-layout
            pulled/PARENT_IMAGE/index.json
            pulled/PARENT_IMAGE/forge-ci-source-manifest.json
          if-no-files-found: error
          retention-days: 1
`
