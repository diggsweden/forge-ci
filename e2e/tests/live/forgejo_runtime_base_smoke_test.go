// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"gopkg.in/yaml.v3"
)

// Keep runtime.yml and the expanded job name for the driver's failed-step markers.
const baseSmokeJob = "Check: runtime smoke (base, amd64)"

func TestForgejo_RuntimeBaseSmoke(t *testing.T) {
	ctx := workContext(t)
	source, err := live.FreezeSelfBuild(ctx, os.Getenv("FORGE_CI_TEST_SOURCE"))
	if err != nil {
		t.Fatal(err)
	}
	revision := requiredEnv(t, "RUNTIME_BASE_REVISION")
	checksum := requiredEnv(t, "RUNTIME_BASE_CLI_SHA256")
	ref, err := baseSmokePin(pinnedImage(t, "RUNTIME_BASE_IMAGE"), revision, checksum)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := remote.Get(ref, remote.WithContext(ctx), remote.WithAuth(authn.Anonymous))
	if err != nil {
		t.Fatal(err)
	}
	if !desc.MediaType.IsImage() || "sha256:"+reviewHash(desc.Manifest) != ref.DigestStr() {
		t.Fatal("expected the pinned native manifest, not an index")
	}
	img, err := desc.Image()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifiedImageLabels(img, "amd64", revision); err != nil {
		t.Fatal(err)
	}
	t.Logf("smoke source=%s base=%s image revision=%s CLI sha256=%s", source.SHA, ref, revision, checksum)

	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		fj, ok := driver.(*live.ForgejoDriver)
		if !ok {
			continue
		}
		t.Run(liveCase(t, string(fj.Endpoint().Name)), func(t *testing.T) {
			pool, ok := fj.Endpoint().Runners.Ordinary(labcontract.LinuxAMD64)
			if !ok || len(pool.Tags) == 0 {
				t.Fatal("runtime smoke requires ordinary linux/amd64 labels")
			}
			layer := live.PublishedLayer{SHA: source.SHA}
			body := baseSmokeWorkflow(t, readLayerFile(ctx, t, layer, ".forgejo/workflows/runtime-images.yml"), pool.Tags, ref, checksum)
			files := map[string]string{".forgejo/workflows/runtime.yml": body}
			for _, path := range []string{"scripts/ci/runtime-smoke.sh", "containers/runtime/Containerfile"} {
				files[path] = readLayerFile(ctx, t, layer, path)
			}
			run := live.RunScenario(ctx, t, fj, live.Scenario{
				Label: "runtime-base-smoke", RepoOpts: live.RepoOpts{ObjectFormat: "sha1"},
				FixtureDir: t.TempDir(), Trigger: runtimeTrigger(t, files, false),
			})
			if _, err := fj.SingleJobLog(ctx, run, baseSmokeJob, pool.Tags...); err != nil {
				t.Fatal(err)
			}
			const artifact = "runtime-smoke-base-amd64"
			ids, err := fj.RunArtifacts(ctx, run, artifact)
			if err != nil {
				t.Fatal(err)
			}
			zip, err := fj.ArtifactZip(ctx, run.Repo, ids[artifact], 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := live.ReadArtifactZip(zip, "", map[string]int64{"receipt.json": 4096}, 4096)
			if err != nil {
				t.Fatal(err)
			}
			if !baseSmokeReceipt(receipt["receipt.json"], run.HeadSHA, ref.String()) {
				t.Fatal("expected base/amd64 receipt for the pushed commit and pinned native digest")
			}
		})
	}
}

func baseSmokePin(image, revision, checksum string) (name.Digest, error) {
	ref, err := name.NewDigest(image, name.StrictValidation)
	if err != nil || ref.Name() != image || !validHex256(strings.TrimPrefix(ref.DigestStr(), "sha256:")) ||
		len(revision) != 40 || strings.Trim(revision, "0123456789abcdef") != "" || !validHex256(checksum) {
		return name.Digest{}, fmt.Errorf("expected canonical base digest, full image revision and CLI SHA-256: %w", live.ErrMissingInput)
	}

	return ref, nil
}

func baseSmokeReceipt(data []byte, head, ref string) bool {
	var got map[string]string

	return head != "" && json.Unmarshal(data, &got) == nil && maps.Equal(got, map[string]string{
		"source": head, "target": "base", "arch": "amd64", "ref": ref,
	})
}

type baseSmokeStep struct {
	Name  string            `yaml:"name,omitempty"`
	Run   string            `yaml:"run"`
	Env   map[string]string `yaml:"env"`
	Extra map[string]any    `yaml:",inline"`
}

// Take only the native smoke steps. Supply the single collected leg locally;
// never inherit the publication workflow's pull credentials or other jobs.
func baseSmokeWorkflow(t *testing.T, body string, tags []string, ref name.Digest, checksum string) string {
	t.Helper()
	var workflow struct {
		Jobs map[string]struct {
			Steps []baseSmokeStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["smoke"].Steps
	const leg = "${{ fromJSON(needs.collect.outputs.smoke-legs)[matrix.target][matrix.arch]."
	inputs := []map[string]string{
		{"EXPECTED_SHA256": leg + "checksum }}"},
		{"FORGEJO_TOKEN": "${{ forgejo.token }}"}, // #nosec G101 -- checkout expression, not a credential.
		{"TARGET": "${{ matrix.target }}"},
		{"TARGET": "${{ matrix.target }}", "ARCH": "${{ matrix.arch }}", "TESTED_REF": leg + "ref }}"},
	}
	if len(steps) != len(inputs) {
		t.Fatal("runtime smoke step count changed")
	}
	for i, step := range steps {
		if !maps.Equal(step.Env, inputs[i]) || len(step.Extra) != 0 || step.Run == "" || strings.Contains(step.Run+step.Name, "${{") {
			t.Fatalf("runtime smoke step %d changed; review the single-leg fixture", i)
		}
	}
	steps[0].Env["EXPECTED_SHA256"] = checksum
	steps[2].Env["TARGET"] = "base"
	steps[2].Run = "test \"$(git rev-parse HEAD)\" = \"$SOURCE_SHA\" || exit 1\n" + steps[2].Run
	steps[3].Env = map[string]string{"TARGET": "base", "ARCH": "amd64", "TESTED_REF": ref.String()}
	job := map[string]any{
		"name": baseSmokeJob, "runs-on": tags, "container": map[string]string{"image": ref.String()},
		"timeout-minutes": 20, "steps": steps,
		"defaults": map[string]any{"run": map[string]string{"shell": "bash"}},
		"env":      map[string]string{"FORGE_CI_PROVIDER": "forgejo", "SOURCE_SHA": "${{ forgejo.sha }}", "GIT_DEFAULT_HASH": "sha1"},
	}
	out, err := yaml.Marshal(map[string]any{"on": []string{"push"}, "jobs": map[string]any{"smoke": job}})
	if err != nil {
		t.Fatal(err)
	}

	return string(out)
}

func TestOfflineForgejoRuntimeBaseSmoke(t *testing.T) {
	image := "registry.invalid/owner/base@sha256:" + strings.Repeat("a", 64)
	revision, checksum := strings.Repeat("b", 40), strings.Repeat("c", 64)
	ref, err := baseSmokePin(image, revision, checksum)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct{ image, revision, checksum string }{
		{"registry.invalid/owner/base:latest", revision, checksum},
		{strings.Replace(image, "@", ":latest@", 1), revision, checksum},
		{image, revision[:12], checksum},
		{image, revision, "sha256:" + checksum},
		{image, revision, ""},
	} {
		if _, err := baseSmokePin(bad.image, bad.revision, bad.checksum); err == nil {
			t.Fatalf("accepted invalid tuple %+v", bad)
		}
	}
	src := readFixtureBytes(t, "../../../.forgejo/workflows/runtime-images.yml")
	tags := []string{"ordinary", "native"}
	body := baseSmokeWorkflow(t, string(src), tags, ref, checksum)
	var workflow struct {
		Jobs map[string]struct {
			Name      string            `yaml:"name"`
			Tags      []string          `yaml:"runs-on"`
			Container map[string]string `yaml:"container"`
			Env       map[string]string `yaml:"env"`
			Steps     []baseSmokeStep   `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["smoke"]
	if len(workflow.Jobs) != 1 || job.Name != "Check: runtime smoke (base, amd64)" || !slices.Equal(job.Tags, tags) ||
		!maps.Equal(job.Container, map[string]string{"image": image}) || job.Env["SOURCE_SHA"] != "${{ forgejo.sha }}" ||
		strings.Count(body, "forgejo.token") != 1 || strings.Contains(body, "secrets.") || strings.Contains(body, "needs.") {
		t.Fatal("expected one isolated native job with only the checkout token")
	}
	steps := job.Steps
	if len(steps) != 4 || steps[0].Env["EXPECTED_SHA256"] != checksum || !strings.Contains(steps[0].Run, "/usr/local/bin/forge-ci") ||
		steps[1].Run != "forge-ci platform checkout --object-format sha1 --depth 1" || steps[1].Env["FORGEJO_TOKEN"] != "${{ forgejo.token }}" ||
		steps[2].Env["TARGET"] != "base" || !strings.Contains(steps[2].Run, `test "$(git rev-parse HEAD)" = "$SOURCE_SHA"`) ||
		!strings.Contains(steps[2].Run, `bash scripts/ci/runtime-smoke.sh "$TARGET" "$go_version"`) ||
		!maps.Equal(steps[3].Env, map[string]string{"TARGET": "base", "ARCH": "amd64", "TESTED_REF": image}) ||
		!strings.Contains(steps[3].Run, "forge-ci artifact upload") {
		t.Fatal("expected checksum, checkout, source-bound native smoke and receipt upload")
	}
	head := strings.Repeat("d", 40)
	receipt := fmt.Sprintf(`{"source":%q,"target":"base","arch":"amd64","ref":%q}`, head, image)
	if !baseSmokeReceipt([]byte(receipt), head, image) {
		t.Fatal("rejected matching receipt")
	}
	for from, to := range map[string]string{head: revision, image: image + "0", "amd64": "arm64", `"base"`: `"full"`} {
		if baseSmokeReceipt([]byte(strings.Replace(receipt, from, to, 1)), head, image) {
			t.Fatalf("accepted receipt after replacing %s", from)
		}
	}
}
