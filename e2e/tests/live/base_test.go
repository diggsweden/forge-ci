// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/packagepublish"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

const (
	baseInput  = "6c1f0d2b8a4e5937c0b1d2e3f4a5968778695a4b3c2d1e0f9a8b7c6d5e4f3a2b"
	baseTag    = baseInput + "-livetest"
	baseLedger = "base-images.ledger.json"
)

func writeBaseLedger(t *testing.T, dir, image, digest string) {
	t.Helper()
	const file = "image-sbom-livetest.cyclonedx.json"
	body := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[]}`)
	if err := os.WriteFile(filepath.Join(dir, file), body, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]map[string]string{{
		"role": "base", "image_kind": "base", "flavor": "livetest", "ref": image + "@" + digest, "digest": digest,
		"candidate_tag": image + ":staging-" + baseTag, "final_tag": image + ":" + baseTag,
		"base_input_id": baseInput, "sbom": file, "sbom_sha256": fmt.Sprintf("%x", sha256.Sum256(body)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, baseLedger), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineBaseInputs(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to exercise base ledger admission")
	}
	dir := t.TempDir()
	const image = "registry.invalid/lab/base"
	writeBaseLedger(t, dir, image, "sha256:"+strings.Repeat("a", 64))
	// #nosec G702 -- operator-selected test binary, fixed arguments.
	cmd := exec.CommandContext(workContext(t), binary, "container", "base-images", "declared-inputs", "--ledger", baseLedger, "--image-repository", image)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var inputs []map[string]string
	if err = json.Unmarshal(out, &inputs); err != nil || len(inputs) != 1 || inputs[0]["flavor"] != "livetest" || inputs[0]["base_input_id"] != baseInput {
		t.Fatalf("unexpected projected inputs: %s", out)
	}
}

func TestSign_BaseImages_AreAcceptedByTheBaseImageVerifier(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			dir := localSigningDir(t)
			repo := auxRepo(workContext(t), t, d, "base-sign")
			user := repo.Owner
			var publisher []byte
			if fj, ok := d.(*live.ForgejoDriver); ok {
				guardImagePackages(workContext(t), t, fj, repo)
				if path, set := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER"); set {
					publisher = forgejoRegistryPublisher(t, fj, repo, path)
				}
			} else if gl, ok := d.(*live.GitLabDriver); ok && os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") == "1" {
				user, publisher = gl.ProjectPublisher(workContext(t), t, repo)
			}
			if publisher != nil {
				defer clear(publisher)
				t.Setenv("DOCKER_CONFIG", t.TempDir())
				registryLogin(workContext(t), t, registryHost(t, d), user, publisher)
			}
			commit, err := d.PushTree(workContext(t), repo, t.TempDir(), live.Trigger{
				Kind: live.TriggerPush, Overlays: map[string]string{"README.md": "Base lineage fixture\n"},
			})
			if err != nil {
				t.Fatal(err)
			}
			image := registryHost(t, d) + "/" + repo.Owner + "/" + repo.Name
			ref, err := name.NewTag(image+":staging-"+baseTag, name.StrictValidation)
			if err != nil {
				t.Fatal(err)
			}
			if err = remote.Write(ref, empty.Image, registryOptions(workContext(t))...); err != nil {
				t.Fatal(err)
			}
			digest, err := empty.Image.Digest()
			if err != nil {
				t.Fatal(err)
			}
			writeBaseLedger(t, dir, image, digest.String())
			trial := releaseTrial{d, repo, buildLabCLI(t), dir}
			trial.verifyBaseLineage(t, image, digest.String(), commit, user, publisher)
			t.Logf("source=%s candidate=%s digest=%s", commit, ref, digest)
		})
	}
}

func forgejoRegistryPublisher(t *testing.T, d *live.ForgejoDriver, repo live.Repo, path string) []byte {
	t.Helper()
	host := registryHost(t, d)
	api, err := url.Parse(d.Endpoint().APIBaseURL)
	if err != nil || api.Scheme != "https" || api.Host != host || d.Endpoint().Owner() != repo.Owner {
		t.Fatal("publisher requires the selected Forgejo owner and registry host")
	}
	token, err := packagepublish.Load(path, host, repo.Owner)
	if err != nil {
		t.Fatal(err)
	}

	return token
}

// The caller supplies a private DOCKER_CONFIG for all hosts in the trial.
func registryLogin(ctx context.Context, t *testing.T, host, user string, token []byte) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "cosign", "login", host, "--username", user, "--password-stdin")
	cmd.Stdin = bytes.NewReader(token)
	if err := cmd.Run(); err != nil {
		t.Fatalf("publisher login at %s: %v", host, err)
	}
}

func (trial releaseTrial) verifyBaseLineage(t *testing.T, image, digest, commit, user string, publisher []byte) {
	t.Helper()
	const workflow = "build-base-images.yml"
	ep := endpointOf(t, trial.driver)
	project := trial.repo.Owner + "/" + trial.repo.Name
	source := ep.WebBaseURL + "/" + project
	password := "-"
	if publisher == nil {
		user, password = requiredEnv(t, "REGISTRY_USERNAME"), requiredEnv(t, "REGISTRY_PASSWORD_FILE")
	}
	run := func(verb, refusal string, extra ...string) {
		t.Helper()
		args := make([]string, 0, 15+len(extra))
		args = append(args, "container", "base-images", verb, "--server-url", ep.WebBaseURL, "--repository", project, "--image-repository", image,
			"--registry", registryHost(t, trial.driver), "--registry-username", user, "--registry-password-file", password)
		cmd := exec.CommandContext(workContext(t), trial.binary, append(args, extra...)...)
		cmd.Stdin = bytes.NewReader(publisher)
		cmd.Dir = trial.dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + trial.dir, "SSL_CERT_FILE=" + suite.session.CAFile(), "FORGE_CI_PROVIDER=" + trial.driver.Name(), "FORGE_CI_COSIGN_TRANSPARENCY=none", "COSIGN_PASSWORD="}
		report := filepath.Join(t.TempDir(), "promotion.env")
		if trial.driver.Name() == "gitlab" {
			cmd.Env = append(cmd.Env, "GITLAB_CI=true", "CI_OUTPUT="+report, "CI_SERVER_URL="+ep.WebBaseURL, "CI_PROJECT_PATH="+project,
				"CI_PIPELINE_URL="+source+"/-/pipelines/42", "CI_PIPELINE_ID=42", "CI_COMMIT_SHA="+commit, "CI_COMMIT_REF_NAME=main")
		} else {
			cmd.Env = append(cmd.Env, "GITHUB_ACTIONS=true", "FORGEJO_ACTIONS=true", "FORGEJO_SERVER_URL="+ep.WebBaseURL,
				"FORGEJO_REPOSITORY="+project, "FORGEJO_RUN_ID=42", "FORGEJO_SHA="+commit,
				"FORGEJO_REF_NAME=main", "FORGEJO_WORKFLOW_REF="+project+"/.forgejo/workflows/"+workflow+"@refs/heads/main")
			if verb == "promote" {
				cmd.Env = append(cmd.Env, "FORGEJO_TOKEN="+ep.Credential.Token)
			}
		}
		out, err := cmd.CombinedOutput()
		if (err != nil) != (refusal != "") || !strings.Contains(string(out), refusal) {
			t.Fatalf("base-images %s: expected refusal %q: %v; %s", verb, refusal, err, (live.RunResult{Details: string(out)}).FailureMarkers())
		}
		if trial.driver.Name() == "gitlab" && verb == "promote" {
			checkBaseReport(t, report, image+"@"+digest, refusal != "")
		}
	}
	run("sign", "", "--ledger", baseLedger, "--workflow", workflow, "--source-sha", commit, "--started-on", "2026-01-01T00:00:00Z", "--method", "kms", "--key", filepath.Join(trial.dir, "cosign.key"))
	pub, err := os.ReadFile(filepath.Join(trial.dir, "cosign.pub"))
	if err != nil {
		t.Fatal(err)
	}
	statement := verifyImageEvidence(workContext(t), t, image+"@"+digest, filepath.Join(trial.dir, "cosign.pub"))
	checkSource(t, statement, source, "main", commit)
	verify := func(expected, refusal string) {
		t.Helper()
		run("promote", refusal, "--ledger", baseLedger, "--base-inputs-json", `[{"flavor":"livetest","base_input_id":"`+baseInput+`"}]`,
			"--expected-source", source, "--expected-workflow", expected, "--cosign-public-key-path", "cosign.pub", "--cosign-public-key-sha256", fmt.Sprintf("%x", sha256.Sum256(pub)))
	}
	final := image + ":" + baseTag
	requireAbsent(workContext(t), t, final)
	verify("some-other-workflow.yml", "failed to verify base image signature and lineage")
	requireAbsent(workContext(t), t, final)
	checkStageDigest(t, image+":staging-"+baseTag, digest)
	verify(workflow, "")
	checkStageDigest(t, final, digest)
	verify(workflow, "")
	checkStageDigest(t, final, digest)
}

func checkBaseReport(t *testing.T, path, ref string, refused bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if refused {
		if !os.IsNotExist(err) && (err != nil || len(data) != 0) {
			t.Fatal("expected no GitLab promotion outputs after refusal")
		}

		return
	}
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"BASE_INPUT_ID":       baseInput,
		"BASE_INPUT_IDS_JSON": `[{"flavor":"livetest","base_input_id":"` + baseInput + `"}]`,
		"BASE_IMAGES_JSON":    `[{"flavor":"livetest","ref":"` + ref + `","base_input_id":"` + baseInput + `"}]`,
	}
	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok || value == "" || want[key] != value {
			t.Fatal("unexpected GitLab base promotion output")
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatal("missing GitLab base promotion outputs")
	}
}
