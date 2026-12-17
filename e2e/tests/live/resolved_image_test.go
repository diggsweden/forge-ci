// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"gopkg.in/yaml.v3"
)

const reviewArtifact = "resolved-release-review"

func TestForgejoLayer_ResolvedImagePlan(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo release-images")
			}
			for _, mode := range []string{"unsigned", "signed"} {
				t.Run(liveCase(t, mode), func(t *testing.T) {
					runResolvedImage(t, d, publishedLayerFor(t, session, d), mode == "signed")
				})
			}
		})
	}
}

func resolvedWorkflow(ctx context.Context, t *testing.T, layer live.PublishedLayer, repo, publisher, signer string) string {
	t.Helper()
	template := string(readFixtureBytes(t, live.FixturePath(ctx, t, "resolved-image/workflow.yml.tmpl")))
	if signer == "" {
		template, _, _ = strings.Cut(template, "\n  sign:")
	}

	return strings.NewReplacer("@REPO@", repo, "@PUBLISH@", publisher, "@SIGNER@", signer,
		"@LAYER@", layer.OwnerRepo, "@SHA@", layer.SHA, "@CHECKSUM@", layer.EngineDigest,
		"@SETUP@", layer.WebBaseURL+"/"+layer.OwnerRepo+"/.forgejo/actions/setup-forge-ci@"+layer.SHA,
		"@WORKFLOW@", layer.OwnerRepo+"/.forgejo/workflows/release-images.yml@"+layer.SHA).Replace(template)
}

func resolvedVariables(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, builder string) map[string]string {
	t.Helper()
	tags := kanikoRoute(t, d)
	if len(layer.RunnerTags) == 0 || slices.Equal(tags, layer.RunnerTags) {
		t.Fatal("require separate ordinary and exclusive restricted Kaniko routes")
	}
	vars := map[string]string{
		"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags), "CI_RUNNER_LABEL_CONTAINER": labelsJSON(tags),
		"CI_IMAGE_BUILDER": "kaniko", "CI_IMAGE_BUILDER_JOB_IMAGE": builder,
	}
	addScanInputs(t, vars)

	return vars
}

func addScanInputs(t *testing.T, vars map[string]string) {
	t.Helper()
	for _, key := range []string{"TRIVY_VULN_DB", "TRIVY_JAVA_DB", "TRIVY_CACHE_DIR", "TRIVY_MAX_AGE"} {
		if value := os.Getenv("FORGE_CI_E2E_" + key); value != "" {
			vars[key] = value
		}
	}
	if !validScanInputs(vars) {
		t.Fatal("select paired Trivy mirrors or an absolute cache and positive maximum age")
	}
}

func validScanInputs(vars map[string]string) bool {
	for _, value := range vars {
		// GitLab interpolates component inputs inside single-quoted shell values.
		if strings.ContainsAny(value, "\r\n\x00'$") {
			return false
		}
	}
	vuln, java := vars["TRIVY_VULN_DB"], vars["TRIVY_JAVA_DB"]
	cache, age := vars["TRIVY_CACHE_DIR"], vars["TRIVY_MAX_AGE"]
	if cache == "" && age == "" {
		if vuln == "" && java == "" {
			return true
		}
		_, first := name.ParseReference(vuln, name.StrictValidation)
		_, second := name.ParseReference(java, name.StrictValidation)

		return first == nil && second == nil
	}
	duration, err := time.ParseDuration(age)

	return vuln == "" && java == "" && filepath.IsAbs(cache) && err == nil && duration > 0
}

func runResolvedImage(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, signed bool) {
	t.Helper()
	host := registryHost(t, d)
	pin := func(key string) string {
		t.Helper()
		image := pinnedImage(t, key)
		if !strings.HasPrefix(image, host+"/") {
			t.Fatalf("%s must be on the selected lab registry", key)
		}

		return image
	}
	publisher := pin("IMAGE_PUBLISH_IMAGE")
	path, scoped := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER")
	ephemeral := signed && os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_SIGNING") == "1"
	if ephemeral && (!scoped || os.Getenv("FORGE_CI_E2E_PROVISION_RELEASE") != "" || os.Getenv("FORGE_CI_E2E_COSIGN_PUBLIC_KEY_FILE") != "") {
		t.Fatal("disposable image signing requires a scoped publisher without external signing inputs")
	}
	scoped = scoped && (!signed || ephemeral)
	user := d.Endpoint().Owner()
	if scoped {
		api, err := url.Parse(d.Endpoint().APIBaseURL)
		if err != nil || api.Host != host || path == "" {
			t.Fatal("image plan requires publisher settings for the same Forgejo and registry host")
		}
	} else {
		user = requiredEnv(t, "REGISTRY_USERNAME")
	}
	var signer, public string
	var secrets map[string]string
	if ephemeral {
		key, password := disposableCosignKey(t)
		secrets = map[string]string{"RELEASE_COSIGN_PRIVATE_KEY": key, "RELEASE_COSIGN_PASSPHRASE": password}
	}
	if signed {
		signer, public = pin("SIGNER_IMAGE"), requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")
	}
	vars := resolvedVariables(t, d, layer, publishKanikoJob(t, d, layer, pin("KANIKO_IMAGE")))
	vars["RELEASE_REGISTRY_USER"] = user
	overlays := map[string]string{}
	var image name.Repository
	var destination string
	var before live.PackageInventory
	run := live.RunScenario(workContext(t), t, d, live.Scenario{
		Label: "resolved", RepoOpts: live.RepoOpts{ObjectFormat: "sha256"}, FixtureDir: fixturePath(t, "resolved-image"),
		Vars: vars, Secrets: secrets, Trigger: live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "resolved.yml", Overlays: overlays},
		BeforePush: func(ctx context.Context, t *testing.T, driver live.ForgeDriver, repo *live.Repo) {
			t.Helper()
			var err error
			destination = strings.ToLower(repo.Name) + "-release"
			image, err = name.NewRepository(host+"/"+strings.ToLower(repo.Owner)+"/"+destination, name.StrictValidation)
			if err != nil {
				t.Fatal(err)
			}
			before = guardImageNames(ctx, t, d, *repo, imagePackageNames{destination})
			switch {
			case scoped:
				if _, err := d.ConfigurePackagePublisher(ctx, *repo, path, "RELEASE_REGISTRY_TOKEN"); err != nil {
					t.Fatal(err)
				}
			case signed:
				provisionRelease(ctx, t, driver, *repo, "image-plan-signed")
			default:
				provisionRelease(ctx, t, driver, *repo, "image-plan")
			}
			overlays[".forgejo/workflows/resolved.yml"] = resolvedWorkflow(ctx, t, layer, image.Name(), publisher, signer)
		},
	})
	after, err := d.OwnerInventory(workContext(t))
	if err != nil {
		t.Fatal(err)
	}
	if !isolatedImagePublication(before, after, destination) {
		t.Fatal("expected only the resolved destination to gain container versions")
	}
	// Forgejo appends matrix values; their order is not part of the plan.
	if err := d.VerifyJobRoute(workContext(t), run, kanikoRoute(t, d), "Images: build (amd64, final)", "Images: build (final, amd64)"); err != nil {
		t.Fatal(err)
	}
	if err := d.VerifyJobRoute(workContext(t), run, layer.RunnerTags, "Images: publish"); err != nil {
		t.Fatal(err)
	}
	if signed {
		if err := d.VerifyJobMarker(workContext(t), run, "sign", "RESOLVED_SIGNATURE_OK", layer.RunnerTags); err != nil {
			t.Fatal(err)
		}
	}
	checkResolvedImage(t, d, run, image, public, layer.RunnerTags)
}

func isolatedImagePublication(before, after live.PackageInventory, destination string) bool {
	other := maps.Clone(after)
	for id, pkg := range after {
		if pkg.Type == "container" && pkg.Name == destination {
			delete(other, id)
		}
	}

	return len(other) < len(after) && maps.Equal(before, other)
}

func TestOfflineResolvedInventory(t *testing.T) {
	before := live.PackageInventory{1: {ID: 1, Type: "container", Name: "scratch-release-other", Version: "old"}}
	after := live.PackageInventory{
		1: before[1],
		2: {ID: 2, Type: "container", Name: "scratch-release", Version: "staging-v0.0.1"},
		3: {ID: 3, Type: "container", Name: "scratch", Version: "staging-v0.0.1"},
	}
	if isolatedImagePublication(before, after, "scratch-release") {
		t.Fatal("accepted publication to the default repository")
	}
	delete(after, 3)
	if !isolatedImagePublication(before, after, "scratch-release") || isolatedImagePublication(before, before, "scratch-release") {
		t.Fatal("expected a new version at the exact destination")
	}
	delete(after, 1)
	if isolatedImagePublication(before, after, "scratch-release") {
		t.Fatal("accepted removal of an unrelated package")
	}
}

// Signatures may have digest-derived version names unknown before the run.
func guardImagePackages(ctx context.Context, t *testing.T, d *live.ForgejoDriver, repo live.Repo) live.PackageInventory {
	t.Helper()

	return guardImageNames(ctx, t, d, repo, []string{strings.ToLower(repo.Name)})
}

type imagePackageNames []string

func (names imagePackageNames) matches(kind, name string) bool {
	return kind == "container" && slices.Contains(names, strings.ToLower(name))
}

func unusedImageNames(ctx context.Context, t *testing.T, d *live.ForgejoDriver, names imagePackageNames) live.PackageInventory {
	t.Helper()
	before, err := d.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range before {
		if names.matches(pkg.Type, pkg.Name) {
			t.Fatalf("image namespace %q already occupied", pkg.Name)
		}
	}

	return before
}

func guardImageNames(ctx context.Context, t *testing.T, d *live.ForgejoDriver, repo live.Repo, names imagePackageNames) live.PackageInventory {
	t.Helper()
	before := unusedImageNames(ctx, t, d, names)
	repo.CleanupPackages(t, "container "+strings.Join(names, ", "), func(clean context.Context) error {
		after, err := d.OwnerInventory(clean)
		if err != nil {
			return err
		}
		for id, pkg := range after {
			if !names.matches(pkg.Type, pkg.Name) {
				continue
			}
			if _, existed := before[id]; existed || pkg.Repository.ID != 0 && pkg.Repository.ID != repo.ID {
				return live.ErrVerification
			}
			if err := d.RemoveConsumerPackage(clean, repo, after, id); err != nil {
				return err
			}
		}

		return nil
	})

	return before
}

func TestOfflineResolvedWorkflow(t *testing.T) {
	layer := live.PublishedLayer{OwnerRepo: "lab/layer", WebBaseURL: "https://lab.invalid", SHA: strings.Repeat("a", 40), EngineDigest: strings.Repeat("b", 64)}
	for _, signer := range []string{"", "lab.invalid/tools/sign@sha256:" + strings.Repeat("c", 64)} {
		body := resolvedWorkflow(workContext(t), t, layer, "lab.invalid/owner/release", "lab.invalid/tools/publish", signer)
		var workflow struct {
			Jobs map[string]yaml.Node `yaml:"jobs"`
		}
		if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
			t.Fatal(err)
		}
		sign, signed := workflow.Jobs["sign"]
		if signed != (signer != "") ||
			!strings.Contains(body, "lab/layer/.forgejo/workflows/release-images.yml@"+layer.SHA) {
			t.Fatal("wrong layer pin or signing boundary")
		}
		checkSigningStep(t, body, sign, signer)
	}
	for _, bad := range []map[string]string{
		{"TRIVY_VULN_DB": "lab.invalid/db/trivy:2"},
		{"TRIVY_CACHE_DIR": "relative", "TRIVY_MAX_AGE": "1h"},
		{"TRIVY_CACHE_DIR": "/cache\nother", "TRIVY_MAX_AGE": "1h"},
		{"TRIVY_CACHE_DIR": "/cache'other", "TRIVY_MAX_AGE": "1h"},
		{"TRIVY_CACHE_DIR": "/cache/${{ vars.NAME }}", "TRIVY_MAX_AGE": "1h"},
		{"TRIVY_CACHE_DIR": "/cache", "TRIVY_MAX_AGE": "0s"},
		{"TRIVY_CACHE_DIR": "/cache", "TRIVY_MAX_AGE": "48h", "TRIVY_JAVA_DB": "lab.invalid/db/java:1"},
	} {
		if validScanInputs(bad) {
			t.Fatalf("admitted incompatible scanner inputs %v", bad)
		}
	}
}

func checkSigningStep(t *testing.T, body string, sign yaml.Node, signer string) {
	t.Helper()
	const key = "secrets.RELEASE_COSIGN_PRIVATE_KEY"
	if signer == "" {
		if strings.Contains(body, key) || strings.Contains(body, "secrets.RELEASE_COSIGN_PASSPHRASE") {
			t.Fatal("unsigned workflow references signing credentials")
		}

		return
	}
	var job struct {
		Container string   `yaml:"container"`
		Needs     []string `yaml:"needs"`
		Steps     []struct {
			Env map[string]string `yaml:"env"`
			Run string            `yaml:"run"`
		} `yaml:"steps"`
	}
	if err := sign.Decode(&job); err != nil {
		t.Fatal(err)
	}
	if job.Container != signer || !slices.Equal(job.Needs, []string{"images", "check"}) ||
		strings.Count(body, key) != 1 || strings.Count(body, "secrets.RELEASE_COSIGN_PASSPHRASE") != 1 {
		t.Fatal("expected one isolated signing job after publication and ledger review")
	}
	for _, step := range job.Steps {
		if step.Env["COSIGN_KEY"] == "${{ "+key+" }}" && step.Env["COSIGN_PASSWORD"] == "${{ secrets.RELEASE_COSIGN_PASSPHRASE }}" &&
			step.Env["FORGE_CI_COSIGN_TRANSPARENCY"] == "none" && strings.Contains(step.Run, "forge-ci container release-images sign") {
			return
		}
	}
	t.Fatal("signing credentials must be confined to the image signing step")
}

func TestOfflineResolvedPolicy(t *testing.T) {
	cli := os.Getenv("FORGE_CI_TEST_BINARY")
	if cli == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	const repo = "lab.invalid/owner/release"
	var workflow struct {
		Jobs map[string]struct {
			Container string `yaml:"container"`
			Steps     []struct {
				ID  string `yaml:"id"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	layer := live.PublishedLayer{OwnerRepo: "lab/layer", SHA: "HEAD"}
	body := resolvedWorkflow(workContext(t), t, layer, repo, "lab.invalid/publisher", "")
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"policy", "check"} {
		if workflow.Jobs[name].Container != "${{ vars.CI_IMAGE_BUILDER_JOB_IMAGE }}" {
			t.Fatalf("%s needs the admitted job image", name)
		}
	}
	dir := t.TempDir()
	output := filepath.Join(dir, "output")
	for _, step := range workflow.Jobs["policy"].Steps {
		if step.ID != "policy" {
			continue
		}
		// Supply only the builder identity; execute the fixture's actual jq policy.
		const builder = `forge-ci() { test "$*" = "container builder-identity" && printf '%064d\n' 1; }; `
		cmd := exec.CommandContext(workContext(t), "bash", "-c", builder+step.Run)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "IMAGE_REPOSITORY=" + repo, "FORGEJO_OUTPUT=" + output}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture policy: %v: %s", err, out)
		}
	}
	plan := filepath.Join(dir, "plan.json")
	// #nosec G702 -- operator-supplied test binary with fixed arguments.
	cmd := exec.CommandContext(workContext(t), cli, "container", "release-images", "plan", "--repository", "owner/release",
		"--server-url", "https://lab.invalid", "--image-repository", repo, "--tag", "v0.0.1", "--output", plan)
	cmd.Dir = fixturePath(t, "resolved-image")
	cmd.Env = []string{"IMAGE_PLAN_JSON=" + strings.TrimPrefix(strings.TrimSpace(string(readFixtureBytes(t, output))), "image-plan=")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("plan fixture: %v: %s", err, out)
	}
	checkResolvedPlan(t, readFixtureBytes(t, plan), repo)
}

func checkResolvedPlan(t *testing.T, data []byte, repo string) {
	t.Helper()
	var plan struct {
		Builds []struct {
			Builder string `json:"builder-material-id"`
		} `json:"builds"`
	}
	if json.Unmarshal(data, &plan) != nil || len(plan.Builds) != 1 {
		t.Fatal("expected one resolved build")
	}
	builder, err := hex.DecodeString(plan.Builds[0].Builder)
	if err != nil || len(builder) != sha256.Size {
		t.Fatal("expected builder material SHA-256")
	}
	want := fmt.Sprintf(`{"builds":[{"name":"final","arch":"amd64","platform":"linux/amd64","container-file":"final/Containerfile",
		"context":"final","target":"selected","build-args":"","labels":"org.example.fixture=resolved-image-plan","builder-material-id":%q,
		"image-repository":%q,"candidate-tag":"staging-v0.0.1","final-tag-name":"v0.0.1"}],
		"images":[{"name":"final","image-repository":%q,"candidate-tag":"staging-v0.0.1","final-tag-name":"v0.0.1",
		"archs":"amd64","scan":true,"image-kind":"release","role":"distroless","provenance-json":"{\"review_fixture\":\"resolved-image-plan\"}"}]}`,
		plan.Builds[0].Builder, repo, repo)
	if !sameSnapshotJSON(data, want) {
		t.Fatal("resolved plan differs from the selected build, destination or default scan policy")
	}
}

func TestOfflineResolvedDelivery(t *testing.T) {
	const repo = "lab.invalid/owner/release"
	const head = "abcdef0123456789"
	bom, inventory := resolvedNames(head)
	child := "sha256:" + strings.Repeat("a", 64)
	index := []byte(`{"schemaVersion":2,"manifests":[{"digest":"` + child + `","platform":{"os":"linux","architecture":"amd64"}}]}`)
	digest := "sha256:" + reviewHash(index)
	native := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`)
	doc := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,
		"metadata":{"component":{"type":"container","name":"lab.invalid/owner/release","bom-ref":"` + repo + `@` + digest + `"}},
		"components":[{"type":"container","name":"` + repo + `@` + child + `","bom-ref":"` + repo + `@` + child + `#linux/amd64",
		"properties":[{"name":"oci:platform","value":"linux/amd64"}],
		"externalReferences":[{"type":"bom","url":"` + inventory + `","hashes":[{"alg":"SHA-256","content":"` + reviewHash(native) + `"}]}]}]}`)
	ledger := []byte(`[{"role":"distroless","image_kind":"release","digest":"` + digest + `","ref":"` + repo + `@` + digest + `",
		"moving_tags":["` + repo + `:v0.0","` + repo + `:v0"],"final_tag":"` + repo + `:v0.0.1","candidate_tag":"` + repo + `:staging-v0.0.1",
		"sbom":"dist/` + bom + `","sbom_sha256":"` + reviewHash(doc) + `","provenance":{"review_fixture":"resolved-image-plan"}}]`)
	files := map[string][]byte{"index-final.json": index, inventory: native, bom: doc, "release-images.json": ledger,
		"trivy-results-final-amd64.json": []byte(`{"SchemaVersion":2,"ArtifactName":"layout"}`)}
	if got, err := resolvedDelivery(files, repo, head); err != nil || got.String() != child {
		t.Fatalf("intact delivery: %v, %v", got, err)
	}
	checkLedgerStep(t, repo, ledger)
	for file, original := range files {
		files[file] = []byte(string(original) + "\n")
		if file == "release-images.json" || file == "trivy-results-final-amd64.json" {
			files[file] = []byte(`[]`)
		}
		if _, err := resolvedDelivery(files, repo, head); err == nil {
			t.Errorf("accepted changed %s", file)
		}
		files[file] = original
	}

	// Keep every enclosing checksum valid so a stale pin cannot mask a
	// disagreement between the index, the BOM and the native inventory.
	other := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct{ name, file, from, to string }{
		{"index_platform", "index-final.json", "amd64", "arm64"},
		{"index_child", "index-final.json", child, other},
		{"bom_child", bom, child, other},
		{"bom_platform", bom, "linux/amd64", "linux/arm64"},
		{"bom_url", bom, inventory, "https://other.invalid/" + inventory},
		{"bom_hash", bom, reviewHash(native), reviewHash(index)},
		{"inventory_format", inventory, "CycloneDX", "other"},
		{"candidate_tag", "release-images.json", "staging-v0.0.1", "staging-other"},
		{"sbom_path", "release-images.json", "dist/", "elsewhere/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := maps.Clone(files)
			changed[tc.file] = bytes.ReplaceAll(files[tc.file], []byte(tc.from), []byte(tc.to))
			newDigest := "sha256:" + reviewHash(changed["index-final.json"])
			repin := func(file string, original, updated []byte) {
				pins := strings.NewReplacer(digest, newDigest, reviewHash(original), reviewHash(updated))
				changed[file] = []byte(pins.Replace(string(changed[file])))
			}
			repin(bom, native, changed[inventory])
			repin("release-images.json", doc, changed[bom])
			if _, err := resolvedDelivery(changed, repo, head); err == nil {
				t.Fatal("accepted contradictory delivery with valid outer hashes")
			}
		})
	}
}

func checkLedgerStep(t *testing.T, repo string, ledger []byte) {
	t.Helper()
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	body := resolvedWorkflow(workContext(t), t, live.PublishedLayer{OwnerRepo: "lab/layer", SHA: "HEAD"}, repo, "lab.invalid/publisher", "")
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["check"].Steps
	if len(steps) != 1 {
		t.Fatal("expected the consumer ledger check")
	}
	output := strings.ReplaceAll(string(ledger), "\n", "")
	for _, value := range []string{output, "[]"} {
		cmd := exec.CommandContext(t.Context(), "bash", "-c", steps[0].Run)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "IMAGE_REPOSITORY=" + repo, "LEDGER_JSON=" + value}
		got, err := cmd.CombinedOutput()
		if value == output {
			if err != nil || string(got) != "RESOLVED_LEDGER_OK:"+reviewHash([]byte(output))+"\n" {
				t.Fatalf("consumer ledger marker: %s (%v)", got, err)
			}
		} else if err == nil || bytes.Contains(got, []byte("RESOLVED_LEDGER_OK")) {
			t.Fatal("consumer accepted an empty ledger")
		}
	}
}

func checkResolvedImage(t *testing.T, d *live.ForgejoDriver, run live.RunResult, image name.Repository, public string, runnerTags []string) {
	t.Helper()
	ctx := workContext(t)
	ids, err := d.RunArtifacts(ctx, run, reviewArtifact, reviewArtifact+"-plan", reviewArtifact+"-layout-final-amd64")
	if err != nil {
		t.Fatal(err)
	}
	checkResolvedPlan(t, forgejoSnapshotFile(t, d, run.Repo, ids[reviewArtifact+"-plan"], "plan.json"), image.Name())
	body, err := d.ArtifactZip(ctx, run.Repo, ids[reviewArtifact], 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	bom, inventory := resolvedNames(run.HeadSHA)
	files, err := live.ReadArtifactZip(body, "", map[string]int64{
		"release-images.json": 1 << 20, "index-final.json": 1 << 20, "trivy-results-final-amd64.json": 32 << 20,
		bom: 1 << 20, inventory: 16 << 20,
	}, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	child, err := resolvedDelivery(files, image.Name(), run.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	// release-images.yml emits the indented ledger with only LF bytes removed.
	output := bytes.ReplaceAll(files["release-images.json"], []byte("\n"), nil)
	if err = d.VerifyJobMarker(ctx, run, "check", "RESOLVED_LEDGER_OK:"+reviewHash(output), runnerTags); err != nil {
		t.Fatal(err)
	}
	opts := scratchRegistryOptions(ctx, t, d)
	index, err := remote.Index(image.Tag("staging-v0.0.1"), opts...)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := index.Digest()
	if err != nil || digest.String() != "sha256:"+reviewHash(files["index-final.json"]) {
		t.Fatal("staged digest differs from retained index")
	}
	img, err := index.Image(child)
	if err != nil {
		t.Fatal(err)
	}
	labels, err := verifiedImageLabels(img, "amd64", run.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	if labels["org.example.fixture"] != "resolved-image-plan" {
		t.Fatal("candidate is missing the label from the resolved build plan")
	}
	stream := mutate.Extract(img)
	defer func() { _ = stream.Close() }()
	marker := readFixtureBytes(t, filepath.Join(fixturePath(t, "resolved-image"), "final", "marker.txt"))
	if err = verifyScratchFiles(stream, map[string][]byte{"marker.txt": marker}); err != nil {
		t.Fatal("unexpected candidate filesystem")
	}
	if public != "" {
		if err = live.VerifyCosignImage(ctx, image.Digest(digest.String()).String(), public); err != nil {
			t.Fatal(err)
		}
	}
	tags, err := remote.List(image, opts...)
	if err != nil || !slices.Contains(tags, "staging-v0.0.1") {
		t.Fatal("expected staged candidate without final promotion")
	}
	for _, tag := range []string{"v0.0.1", "v0.0", "v0", "latest"} {
		if slices.Contains(tags, tag) {
			t.Fatalf("unexpected promoted tag %s", tag)
		}
	}
	t.Logf("candidate=%s child=%s inventory=%s index-bom=%s", digest, child, reviewHash(files[inventory]), reviewHash(files[bom]))
}

// An index descriptor alone does not establish what the builder produced.
func verifiedImageLabels(img v1.Image, arch, commit string) (map[string]string, error) {
	cfg, err := img.ConfigFile()
	if err != nil {
		return nil, err
	}
	if cfg.OS != "linux" || cfg.Architecture != arch || commit == "" || cfg.Config.Labels["org.opencontainers.image.revision"] != commit {
		return nil, fmt.Errorf("expected linux/%s image built from %s: %w", arch, commit, live.ErrVerification)
	}

	return cfg.Config.Labels, nil
}

func resolvedNames(head string) (string, string) {
	stem := "distroless-0.0.1-" + head[:7] + "-analyzed-container-"

	return stem + "index-sbom.cyclonedx.json", stem + "linux-amd64-sbom.cyclonedx.json"
}

func reviewHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func resolvedDelivery(files map[string][]byte, repo, head string) (v1.Hash, error) {
	bom, inventory := resolvedNames(head)
	raw := files["index-final.json"]
	digest := "sha256:" + reviewHash(raw)
	var index v1.IndexManifest
	if json.Unmarshal(raw, &index) != nil || index.SchemaVersion != 2 || len(index.Manifests) != 1 {
		return v1.Hash{}, fmt.Errorf("candidate index: %w", live.ErrVerification)
	}
	child := index.Manifests[0]
	p := child.Platform
	if p == nil || p.OS != "linux" || p.Architecture != "amd64" || p.Variant != "" || child.Digest.Algorithm != "sha256" {
		return v1.Hash{}, fmt.Errorf("candidate platform: %w", live.ErrVerification)
	}
	ledger := fmt.Sprintf(`[{"role":"distroless","image_kind":"release","ref":%q,"digest":%q,"final_tag":%q,
		"moving_tags":[%q,%q],"candidate_tag":%q,"sbom":%q,"sbom_sha256":%q,"provenance":{"review_fixture":"resolved-image-plan"}}]`,
		repo+"@"+digest, digest, repo+":v0.0.1", repo+":v0.0", repo+":v0", repo+":staging-v0.0.1", "dist/"+bom, reviewHash(files[bom]))
	if !sameSnapshotJSON(files["release-images.json"], ledger) {
		return v1.Hash{}, fmt.Errorf("candidate ledger: %w", live.ErrVerification)
	}
	if !resolvedReports(files, inventory, bom, repo, digest, child.Digest.String()) {
		return v1.Hash{}, fmt.Errorf("candidate reports: %w", live.ErrVerification)
	}

	return child.Digest, nil
}

func resolvedReports(files map[string][]byte, inventory, bom, repo, digest, child string) bool {
	var scan struct {
		SchemaVersion int    `json:"SchemaVersion"`
		ArtifactName  string `json:"ArtifactName"`
	}
	var header struct {
		Format string `json:"bomFormat"`
		Spec   string `json:"specVersion"`
	}
	ref := repo + "@" + child
	want := fmt.Sprintf(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,
		"metadata":{"component":{"type":"container","name":%q,"bom-ref":%q}},
		"components":[{"type":"container","name":%q,"bom-ref":%q,
		"properties":[{"name":"oci:platform","value":"linux/amd64"}],
		"externalReferences":[{"type":"bom","url":%q,"hashes":[{"alg":"SHA-256","content":%q}]}]}]}`,
		repo, repo+"@"+digest, ref, ref+"#linux/amd64", inventory, reviewHash(files[inventory]))

	return json.Unmarshal(files["trivy-results-final-amd64.json"], &scan) == nil && scan.SchemaVersion == 2 && scan.ArtifactName != "" &&
		json.Unmarshal(files[inventory], &header) == nil && header.Format == "CycloneDX" && header.Spec != "" &&
		sameSnapshotJSON(files[bom], want)
}
