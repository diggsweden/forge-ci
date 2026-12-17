// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestGitLabPromotion_NamedStageMultiImageRollback(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		if d.Name() == "gitlab" {
			t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) { runStage(t, d, d) })
		}
	}
}

func TestPromotion_CrossRegistry(t *testing.T) {
	_, drivers := openLabDrivers(t)
	if len(drivers) != 2 {
		t.Skip("select one Forgejo source and one GitLab destination")
	}
	src, dst := drivers[0], drivers[1]
	if src.Name() == "gitlab" {
		src, dst = dst, src
	}
	if src.Name() != "forgejo" || dst.Name() != "gitlab" || registryHost(t, src) == registryHost(t, dst) {
		t.Skip("requires distinct Forgejo and GitLab registries")
	}
	t.Run(liveCase(t, string(endpointOf(t, src).Name)+"-to-"+string(endpointOf(t, dst).Name)), func(t *testing.T) { runStage(t, src, dst) })
}

type stageTrial struct {
	releaseTrial
	image, prefix, key string
	sourceOptions      []remote.Option
}

func localSigningDir(t *testing.T) string {
	t.Helper()
	t.Setenv("SSL_CERT_FILE", suite.session.CAFile())

	return ephemeralSigningDir(t)
}

func ephemeralSigningDir(t *testing.T) string {
	t.Helper()
	t.Setenv("FORGE_CI_COSIGN_TRANSPARENCY", "none")
	t.Setenv("COSIGN_PASSWORD", "")
	keys := t.TempDir()
	gen := exec.CommandContext(workContext(t), "cosign", "generate-key-pair")
	gen.Dir = keys
	if err := gen.Run(); err != nil {
		t.Fatal(err)
	}

	return keys
}

func runStage(t *testing.T, src, dst live.ForgeDriver) {
	t.Helper()
	keys := localSigningDir(t)
	source := auxRepo(workContext(t), t, src, "stage-source")
	if fj, ok := src.(*live.ForgejoDriver); ok {
		guardImagePackages(workContext(t), t, fj, source)
	}
	dest := auxRepo(workContext(t), t, dst, "stage-destination")
	sourceOptions := stagePublishers(t, src, source, dst, dest)
	project := source.Owner + "/" + source.Name
	prefix := registryHost(t, dst) + "/" + dest.Owner + "/" + dest.Name
	target := prefix + "/" + project
	trial := stageTrial{
		releaseTrial: releaseTrial{src, source, buildLabCLI(t), ""},
		image:        registryHost(t, src) + "/" + project, prefix: prefix,
		key: filepath.Join(keys, "cosign.key"), sourceOptions: sourceOptions,
	}
	old := trial.generation(t, "v0.0.1")
	trial.command(t, "promote", "v0.0.1")
	checkStage(t, target, old)
	next := trial.generation(t, "v0.0.2")
	trial.command(t, "promote", "v9.9.9")
	checkStage(t, target, old)
	for suffix, digest := range next {
		if old[suffix] == digest {
			t.Fatal("indistinguishable generations")
		}
		requireAbsent(workContext(t), t, target+":v0.0.2-"+suffix)
	}
	if gl, ok := src.(*live.GitLabDriver); ok {
		trial.retryStage(t, gl, dest, target, old, next)
	} else {
		trial.command(t, "promote", "v0.0.2")
	}
	checkStage(t, target, next)
	trial.command(t, "rollback", "v0.0.2")
	checkStage(t, target, old)
	for version, set := range map[string]map[string]string{"v0.0.1": old, "v0.0.2": next} {
		for suffix, digest := range set {
			checkStageDigestWith(t, trial.image+":"+version+"-"+suffix, digest, trial.sourceOptions)
			checkStageDigest(t, target+":"+version+"-"+suffix, digest)
			key := filepath.Join(keys, "cosign.pub")
			statement := verifyImageEvidence(workContext(t), t, target+"@"+digest, key)
			checkStageSource(t, statement, version)
			if src.Name() != dst.Name() {
				checkCopiedSignature(t, target+"@"+digest, key)
			}
			t.Logf("verified after rollback: %s:%s-%s digest=%s", target, version, suffix, digest)
		}
	}
}

// Roll back with the failed job's original journal. The successful retry
// sees already-moved pointers and cannot reconstruct the first generation.
func (s stageTrial) retryStage(t *testing.T, d *live.GitLabDriver, dest live.Repo, target string, old, next map[string]string) {
	t.Helper()
	ctx := workContext(t)
	layer := publishedLayerFor(t, suite.session, d)
	ledger := readFixtureBytes(t, filepath.Join(s.dir, "dist", "release-images.json"))
	d.ProvisionStagePromotion(ctx, t, s.repo, dest)
	run := interruptPromotion(ctx, t, d, s.repo, "true", promotionWorkflow(t, layer, ledger, s.prefix))
	checkStage(t, target, next)
	images := make([]live.Promotion, 0, len(next))
	for role, digest := range next {
		images = append(images, live.Promotion{
			Ref: s.image + "@" + digest, Digest: digest, Candidate: s.image + ":staging-v0.0.2-" + role,
			QAPointer: target + ":stage-qa-" + role, Previous: old[role],
		})
	}
	original, err := d.RetryPromotion(ctx, s.repo, run, images)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(s.dir, "qa.jsonl"), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Cosign reads the destination through Docker config. Keep the source
// login separate so it cannot be overwritten by a second grant on that host.
func stagePublishers(t *testing.T, src live.ForgeDriver, source live.Repo, dst live.ForgeDriver, dest live.Repo) []remote.Option {
	t.Helper()
	ctx := workContext(t)
	path, scoped := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER")
	project := os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") == "1"
	if !scoped && !project {
		return registryOptions(ctx)
	}
	gl, ok := dst.(*live.GitLabDriver)
	fj, cross := src.(*live.ForgejoDriver)
	if !ok || scoped != cross || !project {
		t.Fatal("stage publication requires GITLAB_PROJECT_PUBLISHER=1 and PACKAGE_PUBLISHER only for a Forgejo source")
	}
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	user, token := gl.ProjectPublisher(ctx, t, dest)
	defer clear(token)
	registryLogin(ctx, t, registryHost(t, gl), user, token)
	stagePassword(t, "STAGE_", user, token)
	if cross {
		publisher := forgejoRegistryPublisher(t, fj, source, path)
		defer clear(publisher)
		registryLogin(ctx, t, registryHost(t, fj), source.Owner, publisher)
		stagePassword(t, "", source.Owner, publisher)

		return registryOptions(ctx)
	}
	reader, publisher := gl.ProjectPublisher(ctx, t, source)
	defer clear(publisher)
	stagePassword(t, "", reader, publisher)

	return projectRegistryOptions(ctx, t, gl, reader, publisher)
}

// Rollback reserves stdin for the provider token.
func stagePassword(t *testing.T, prefix, user string, token []byte) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(file, token, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_E2E_"+prefix+"REGISTRY_USERNAME", user)
	t.Setenv("FORGE_CI_E2E_"+prefix+"REGISTRY_PASSWORD_FILE", file)
}

func checkSource(t *testing.T, statement []byte, repository, version, commit string) {
	t.Helper()
	if err := verifySource(statement, repository, version, commit, false); err != nil {
		t.Fatal(err)
	}
}

// The stage fixture has neither a base image input nor a Go dependency
// manifest. Normal consumer releases can legitimately include both.
func checkStageSource(t *testing.T, statement []byte, version string) {
	t.Helper()
	if err := verifySource(statement, "https://example.invalid/lab/source", version, strings.Repeat("a", 40), true); err != nil {
		t.Fatal(err)
	}
}

func verifySource(statement []byte, repository, version, commit string, sourceOnly bool) error {
	var stmt struct {
		Predicate struct {
			BuildDefinition struct {
				ResolvedDependencies []struct {
					URI    string            `json:"uri"`
					Digest map[string]string `json:"digest"`
				} `json:"resolvedDependencies"`
			} `json:"buildDefinition"`
		} `json:"predicate"`
	}
	if err := json.Unmarshal(statement, &stmt); err != nil {
		return err
	}
	deps := stmt.Predicate.BuildDefinition.ResolvedDependencies
	if sourceOnly && len(deps) != 1 {
		return fmt.Errorf("expected only the source dependency for %s, got %d: %w", version, len(deps), live.ErrVerification)
	}
	found := false
	for _, dep := range deps {
		if _, ok := dep.Digest["gitCommit"]; !ok {
			continue
		}
		if found || dep.URI != "git+"+repository+"@"+version || len(dep.Digest) != 1 || dep.Digest["gitCommit"] != commit {
			return fmt.Errorf("unexpected source dependency for %s: %w", version, live.ErrVerification)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("missing source dependency for %s: %w", version, live.ErrVerification)
	}

	return nil
}

func TestOfflineStageDependencies(t *testing.T) {
	const source = `{"uri":"git+https://example.invalid/app@v1","digest":{"gitCommit":"abc"}}`
	const extra = `{"uri":"pkg:generic/other","digest":{"sha256":"def"}}`
	for _, tc := range []struct {
		name, deps     string
		stage, release bool
	}{
		{"source", source, true, true},
		{"missing", extra, false, false},
		{"duplicate", source + "," + source, false, false},
		{"extra", source + "," + extra, false, true},
		{"other repository", strings.Replace(source, "/app", "/other", 1), false, false},
		{"other tag", strings.Replace(source, "@v1", "@v2", 1), false, false},
		{"other commit", strings.Replace(source, "abc", "def", 1), false, false},
		{"extra digest", strings.Replace(source, `"abc"`, `"abc","sha256":"def"`, 1), false, false},
	} {
		body := []byte(`{"predicate":{"buildDefinition":{"resolvedDependencies":[` + tc.deps + `]}}}`)
		if err := verifySource(body, "https://example.invalid/app", "v1", "abc", true); (err == nil) != tc.stage {
			t.Errorf("%s: unexpected stage verdict %v", tc.name, err)
		}
		if err := verifySource(body, "https://example.invalid/app", "v1", "abc", false); (err == nil) != tc.release {
			t.Errorf("%s: unexpected release verdict %v", tc.name, err)
		}
	}
}

func verifyImageEvidence(ctx context.Context, t *testing.T, ref, key string) []byte {
	t.Helper()
	if err := live.VerifyCosignImage(ctx, ref, key); err != nil {
		t.Fatal(err)
	}
	if _, err := live.VerifyCosignAttestation(ctx, ref, "cyclonedx", key); err != nil {
		t.Fatal(err)
	}
	envelope, err := live.VerifyCosignAttestation(ctx, ref, "slsaprovenance1", key)
	if err != nil {
		t.Fatal(err)
	}

	var signed struct {
		Payload []byte `json:"payload"`
	}
	if err := json.Unmarshal(envelope, &signed); err != nil || len(signed.Payload) == 0 {
		t.Fatal("expected one verified provenance envelope")
	}

	return signed.Payload
}

func checkStage(t *testing.T, target string, set map[string]string) {
	t.Helper()
	for suffix, digest := range set {
		checkStageDigest(t, target+":stage-qa-"+suffix, digest)
	}
}

func checkStageDigest(t *testing.T, ref, want string) {
	t.Helper()
	checkStageDigestWith(t, ref, want, registryOptions(workContext(t)))
}

func checkStageDigestWith(t *testing.T, ref, want string, opts []remote.Option) {
	t.Helper()
	if got, err := live.ResolveOCIDigest(workContext(t), ref, opts...); err != nil || got != want {
		t.Fatalf("%s = %s want %s: %v", ref, got, want, err)
	}
}

func (s *stageTrial) generation(t *testing.T, version string) map[string]string {
	t.Helper()
	s.dir = t.TempDir()
	set := map[string]string{}
	for _, suffix := range []string{"go", "rust"} {
		img, err := random.Image(1024, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, prefix := range []string{"staging-", ""} {
			ref, parseErr := name.NewTag(s.image+":"+prefix+version+"-"+suffix, name.StrictValidation)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			if err = remote.Write(ref, img, s.sourceOptions...); err != nil {
				t.Fatal(err)
			}
		}
		hash, err := img.Digest()
		if err != nil {
			t.Fatal(err)
		}
		set[suffix] = hash.String()
	}
	writeStageLedger(t, s.dir, s.image, version, set, s.binary)
	s.command(t, "sign", version)

	return set
}

func writeStageLedger(t *testing.T, dir, image, version string, set map[string]string, binary string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dir, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := make([]map[string]string, 0, 2)
	for _, suffix := range []string{"go", "rust"} {
		digest := set[suffix]
		tag := version + "-" + suffix
		file := "image-sbom-stage-" + tag + ".cyclonedx.json"
		body := []byte(fmt.Sprintf(`{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"metadata":{"component":{"type":"container","name":"%s/%s","version":"%s","bom-ref":"%s:%s"}},"components":[]}`, image, suffix, version, image, tag))
		if err := os.WriteFile(filepath.Join(dir, file), body, 0o600); err != nil {
			t.Fatal(err)
		}
		ledger = append(ledger, map[string]string{"role": suffix, "ref": image + "@" + digest, "digest": digest, "candidate_tag": image + ":staging-" + tag, "final_tag": image + ":" + tag, "sbom": file, "sbom_sha256": fmt.Sprintf("%x", sha256.Sum256(body))})
	}
	raw, err := json.Marshal(ledger)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "dist", "release-images.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// Use the producer's actual envelope with a fixed, synthetic runner identity.
	// #nosec G702 -- operator-selected test binary, fixture ledger.
	cmd := exec.CommandContext(workContext(t), binary, "release", "provenance",
		"--image-ledger", "dist/release-images.json", "--image-repository", image,
		"--workflow", ".gitlab-ci.yml", "--go-sum", "", "--started-on", "2026-06-01T00:00:00Z",
		"--output", "dist/slsa-provenance.intoto.json")
	cmd.Dir = dir
	cmd.Env = []string{"GITLAB_CI=true", "CI_SERVER_URL=https://example.invalid", "CI_PROJECT_PATH=lab/source",
		"CI_PIPELINE_URL=https://example.invalid/lab/source/-/pipelines/1", "CI_PIPELINE_ID=1",
		"CI_COMMIT_REF_NAME=" + version, "CI_COMMIT_SHA=" + strings.Repeat("a", 40)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stage provenance: %v: %s", err, out)
	}
}

func TestOfflineStageLedger(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to exercise ledger admission")
	}
	dir := t.TempDir()
	writeStageLedger(t, dir, "registry.invalid/lab/source", "v0.0.2", map[string]string{"go": "sha256:" + strings.Repeat("a", 64), "rust": "sha256:" + strings.Repeat("b", 64)}, binary)
	checkStageSource(t, readFixtureBytes(t, filepath.Join(dir, "dist", "slsa-provenance.intoto.json")), "v0.0.2")
	for _, tag := range []string{"v0.0.2", "v9.9.9"} {
		// #nosec G702 -- operator-selected test binary, fixed arguments.
		cmd := exec.CommandContext(workContext(t), binary, "container", "ledger", "validate", "--tag", tag)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if tag == "v0.0.2" && err != nil {
			t.Fatalf("valid stage: %v: %s", err, out)
		}
		if tag == "v9.9.9" && (err == nil || !strings.Contains(string(out), "must be scoped to release tag")) {
			t.Fatalf("wrong release: %v: %s", err, out)
		}
	}
}

func (s stageTrial) command(t *testing.T, verb, version string) {
	t.Helper()
	ep := endpointOf(t, s.driver)
	host, _, _ := strings.Cut(s.image, "/")
	target, _, _ := strings.Cut(s.prefix, "/")
	args := []string{"container", "release-images", verb, "--tag", version, "--registry", host, "--image-repository", s.image,
		"--server-url", ep.WebBaseURL, "--repository", s.repo.Owner + "/" + s.repo.Name, "--registry-username", requiredEnv(t, "REGISTRY_USERNAME"), "--registry-password-file", requiredEnv(t, "REGISTRY_PASSWORD_FILE")}
	if verb == "sign" {
		args = append(args, "--method", "kms", "--key", s.key, "--sbom-path-pattern", `^image-sbom-stage-v[0-9.]+-(go|rust)\.cyclonedx\.json$`)
	} else {
		args = append(args, "--stage", "qa", "--stage-repo", s.prefix, "--stage-registry", target, "--journal", "qa.jsonl")
		if host != target || os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") == "1" {
			args = append(args, "--stage-registry-username", requiredEnv(t, "STAGE_REGISTRY_USERNAME"), "--stage-registry-password-file", requiredEnv(t, "STAGE_REGISTRY_PASSWORD_FILE"))
		}
	}
	if verb == "rollback" {
		args = append(args, "--dry-run=false", "--provider-token-file", "-")
	}
	cmd := exec.CommandContext(workContext(t), s.binary, args...)
	cmd.Dir = s.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.dir, "SSL_CERT_FILE=" + suite.session.CAFile(),
		"FORGE_CI_PROVIDER=" + s.driver.Name(), "FORGE_CI_COSIGN_TRANSPARENCY=none", "COSIGN_PASSWORD="}
	if verb == "rollback" {
		cmd.Stdin = strings.NewReader(ep.Credential.Token)
	}
	out, err := cmd.CombinedOutput()
	if version == "v9.9.9" {
		if err == nil || !strings.Contains(string(out), "must be scoped to release tag") {
			t.Fatalf("expected release identity refusal: %v", err)
		}

		return
	}
	if err != nil {
		t.Fatalf("%s %s: %v; %s", verb, version, err, (live.RunResult{Details: string(out)}).FailureMarkers())
	}
}
