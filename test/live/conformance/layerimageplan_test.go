// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package conformance_test

import (
	"crypto/rand"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/test/live/internal/livetest"
)

// TestForgejoLayer_ResolvedImagePlan publishes one consumer-resolved release
// image through release-images.yml in a public SHA-256 consumer. Base images
// go through the base-images lifecycle, which hello-base-images covers.
func TestForgejoLayer_ResolvedImagePlan(t *testing.T) {
	livetest.RegisterLiveScenario(t)
	runResolvedImagePlan(t, false)
}

func TestForgejoLayer_ResolvedImagePlanSigned(t *testing.T) {
	livetest.RegisterLiveScenario(t)
	runResolvedImagePlan(t, true)
}

func runResolvedImagePlan(t *testing.T, signed bool) {
	t.Helper()

	jobImage := os.Getenv("FORGE_CI_LIVE_IMAGE_PLAN_JOB_IMAGE")
	if jobImage == "" {
		t.Skip("set FORGE_CI_LIVE_IMAGE_PLAN_JOB_IMAGE to the lab kaniko job image for this focused scenario")
	}

	facts, err := resolvedImagePlanTrivyFacts(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}

	if signed {
		if err := requireRestrictedSignedImagePlanRoute(os.Getenv); err != nil {
			t.Fatal(err)
		}
	}

	scenario := requireLayerRunnerFor(t, os.Getenv("FORGE_CI_LIVE_IMAGE_PLAN_RUNNER_LABEL"))

	target := scenario.target
	if livetest.RunnerArch(t, target) != "amd64" {
		t.Skip("this focused image-filesystem canary currently verifies linux/amd64")
	}

	registry, err := livetest.RegistryHost(target)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(jobImage, registry+"/") || !container.ValidDigestPinnedRef(jobImage) {
		t.Fatal("the focused scenario requires a digest-pinned job image on the admitted lab registry")
	}

	publishImage := os.Getenv("FORGE_CI_LIVE_IMAGE_PLAN_PUBLISH_IMAGE")
	if publishImage != "" && (!strings.HasPrefix(publishImage, registry+"/") || !container.ValidDigestPinnedRef(publishImage)) {
		t.Fatal("the focused scenario requires the publisher image to be digest-pinned on the admitted lab registry")
	}

	facts = append(facts, "RENDER_IMAGE_PLAN_PUBLISH_IMAGE", strconv.Quote(publishImage))
	signerImage := ""

	if signed {
		var ok bool

		signerImage, ok = livetest.SignerImage(t)
		if !ok {
			t.Skip("the signed image smoke needs the pinned signer image")
		}

		if !strings.HasPrefix(signerImage, registry+"/") {
			t.Fatal("the signed smoke requires a signer image on the admitted lab registry")
		}
	}

	facts = append(facts, "RENDER_IMAGE_PLAN_SIGN", strconv.FormatBool(signed), "RENDER_IMAGE_PLAN_SIGNER", strconv.Quote(signerImage))

	livetest.Admitted(t)

	// The admitted job image names this exact scratch layer coordinate.
	scenario = provisionLayerScenario(t, scenario, livetest.ConsumerTrial, false, "sha256")
	repo := scenario.repo
	livetest.SweepPackagesAfter(t, target, repo)
	livetest.SetRepoVariable(t, target, repo, "CI_IMAGE_BUILDER", "kaniko")
	livetest.SetRepoVariable(t, target, repo, "CI_IMAGE_BUILDER_JOB_IMAGE", jobImage)
	livetest.SetRepoVariable(t, target, repo, "RELEASE_REGISTRY_USER", target.CredentialUsername)
	livetest.SetRepoSecret(t, target, repo, "RELEASE_REGISTRY_TOKEN", target.Token)
	repository := registry + "/" + strings.ToLower(livetest.RepoSlug(target, repo)) + "-release"
	secrets := map[string]string{"RELEASE_REGISTRY_TOKEN": target.Token}

	var publicKey string

	if signed {
		passphrase := rand.Text()
		privateKey, public := livetest.CosignKeyWithPassword(t, t.TempDir(), passphrase)

		key, err := os.ReadFile(privateKey)
		if err != nil {
			t.Fatal(err)
		}

		livetest.SetRepoSecret(t, target, repo, "RELEASE_COSIGN_PRIVATE_KEY", string(key))
		livetest.SetRepoSecret(t, target, repo, "RELEASE_COSIGN_PASSPHRASE", passphrase)

		secrets["RELEASE_COSIGN_PRIVATE_KEY"] = string(key)
		secrets["RELEASE_COSIGN_PASSPHRASE"] = passphrase
		publicKey = public
	}

	livetest.CommitFiles(t, target, repo, livetest.FileCommit{
		Branch: layerMain, Message: "test: resolved release image plan", Files: map[string]string{
			".forgejo/workflows/resolved-image-plan.yml": scenario.render(t, resolvedImagePlanFixture, append(facts, "RENDER_IMAGE_REPOSITORY", repository)...),
			"final/Containerfile":                        resolvedImagePlanContainerfile,
			"final/marker.sh":                            imagePlanMarker,
		},
	})
	run := livetest.WaitForConsumerRun(t, target, repo, "resolved-image-plan.yml", "push", "")
	scenario.requireStatus(t, run, jobSuccess, secrets)

	const artifact = "resolved-release-review"

	tree, err := imagePlanArtifactTree(livetest.RunArtifacts(t, target, repo, run.ID), artifact, maxReleaseFile,
		func(id int64) []byte { return livetest.ArtifactZIP(t, target, repo, id) })
	if err != nil {
		t.Fatalf("run %d review artifacts: %v", run.ID, err)
	}

	final, child, err := imagePlanFinalReview(tree, repository)
	if err != nil {
		t.Fatalf("run %d artifact %s: %v", run.ID, artifact, err)
	}

	served, found := livetest.ImageDigest(t, target, repo+"-release", "staging-v0.0.1")
	if !found || served != final.Digest {
		t.Fatal("delivered index bytes do not identify the registry-served candidate")
	}
	// Read the exact child bound by both retained index and BOM, not a
	// mutable tag. No container or product binary is executed.
	hashes := livetest.ImageFileSHA256(t, target, repo+"-release", child, []string{"/marker.sh"})
	if hashes["marker.sh"] != imagePlanSHA256([]byte(imagePlanMarker)) {
		t.Fatal("index child does not contain the selected target's marker")
	}

	if signed {
		auth := livetest.RegistryAuthConfigDir(t, target, t.TempDir())

		verified := livetest.CLIIn(t, target, repo, livetest.RunOptions{Env: map[string]string{"DOCKER_CONFIG": auth}},
			"validate", "container-signature", final.Ref, "--method", "kms", "--key", publicKey)
		if verified.ExitCode != 0 {
			t.Fatalf("verify the published image digest %s: %s", final.Ref, verified.Combined())
		}

		if _, promoted := livetest.ImageDigest(t, target, repo+"-release", "v0.0.1"); promoted {
			t.Fatal("the signed candidate smoke must not publish the final release tag")
		}

		t.Logf("verified the candidate's registry signature for %s", final.Ref)
	}

	t.Logf("release evidence verified: run=%d index=%s child=%s inventory-sha256=%s index-bom-sha256=%s artifact=%s", run.ID, final.Ref, child, imagePlanSHA256(tree[strings.Replace(strings.TrimPrefix(final.SBOM, "dist/"), "-index-sbom.", "-linux-amd64-sbom.", 1)]), final.SBOMSHA256, artifact)
}

// imagePlanArtifactTree shares only byte acquisition mechanics. A missing tree
// remains nil for the review validator to reject. Listing and bounded
// download stay with the caller's exact target, repository and run.
func imagePlanArtifactTree(artifacts []livetest.RunArtifact, name string, limit int64, download func(int64) []byte) (map[string][]byte, error) {
	var tree map[string][]byte

	for _, artifact := range artifacts {
		if artifact.Name != name {
			continue
		}

		if tree != nil {
			return nil, fmt.Errorf("duplicate review artifact %q", name)
		}

		var err error

		tree, err = livetest.ZIPTree(download(artifact.ID), limit)
		if err != nil {
			return nil, err
		}
	}

	return tree, nil
}
