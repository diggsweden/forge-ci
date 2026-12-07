// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package conformance_test

// These fixture checks run without a provider or the live tag.
import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/domain/security"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

//go:embed testdata/layer/resolved-image-plan.yml
var resolvedImagePlanFixture string

const (
	resolvedImagePlanContainerfile = "FROM scratch AS unused\nCOPY missing-unused-file /unused\nFROM scratch AS selected\nCOPY marker.sh /marker.sh\n"
	imagePlanMarker                = "#!/bin/sh\nprintf 'resolved image policy final\\n'\n"
)

func resolvedImagePlanTrivyFacts(getenv func(string) string) ([]string, error) {
	const prefix = "FORGE_CI_LIVE_IMAGE_PLAN_TRIVY_"

	vuln, java := getenv(prefix+"VULN_DB"), getenv(prefix+"JAVA_DB")
	cache, age := getenv(prefix+"CACHE_DIR"), getenv(prefix+"MAX_AGE")

	var maxAge time.Duration

	if age != "" {
		var err error

		maxAge, err = time.ParseDuration(age)
		if err != nil || maxAge <= 0 {
			return nil, fmt.Errorf("%sMAX_AGE must be a positive duration such as 48h", prefix)
		}
	}

	if _, err := security.NewTrivyDBSources(security.TrivyDBOptions{
		Vulnerability: vuln, Java: java, CacheDir: cache, MaxAge: maxAge,
	}); err != nil {
		return nil, err
	}

	var facts []string

	for _, entry := range []struct{ key, value string }{
		{"RENDER_TRIVY_VULN_DB", vuln}, {"RENDER_TRIVY_JAVA_DB", java},
		{"RENDER_TRIVY_CACHE_DIR", cache}, {"RENDER_TRIVY_MAX_AGE", age},
	} {
		if strings.Contains(entry.value, "${{") || strings.ContainsAny(entry.value, "\r\n") {
			return nil, fmt.Errorf("%s must be a literal workflow input", entry.key)
		}

		literal, err := json.Marshal(entry.value)
		if err != nil {
			return nil, err
		}

		facts = append(facts, entry.key, string(literal))
	}

	return facts, nil
}

// Run after Trivy input validation. A restricted signed smoke must not fall
// back to the ordinary runner or its default publisher image. The exclusive
// label is validated against the contract separately; it proves routing only.
func requireRestrictedSignedImagePlanRoute(getenv func(string) string) error {
	const prefix = "FORGE_CI_LIVE_IMAGE_PLAN_"
	if getenv(prefix+"TRIVY_VULN_DB") == "" && getenv(prefix+"TRIVY_CACHE_DIR") == "" {
		return nil
	}

	if getenv(prefix+"RUNNER_LABEL") == "" || getenv(prefix+"PUBLISH_IMAGE") == "" {
		return fmt.Errorf("restricted signed smoke requires both %sRUNNER_LABEL and %sPUBLISH_IMAGE", prefix, prefix)
	}

	return nil
}

func TestResolvedImagePlanRestrictedSigningHasNoDefaultRoute(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		mirror, cache, runner, publisher string
		allowed                          bool
	}{
		{name: "connected defaults", allowed: true},
		{name: "mirror without a route", mirror: "registry.example/db:2", publisher: "pinned"},
		{name: "cache without a publisher", cache: "/staged/trivy", runner: "exclusive"},
		{name: "dedicated mirror route", mirror: "registry.example/db:2", runner: "exclusive", publisher: "pinned", allowed: true},
		{name: "dedicated cache route", cache: "/staged/trivy", runner: "exclusive", publisher: "pinned", allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := map[string]string{
				"FORGE_CI_LIVE_IMAGE_PLAN_TRIVY_VULN_DB":   tc.mirror,
				"FORGE_CI_LIVE_IMAGE_PLAN_TRIVY_CACHE_DIR": tc.cache,
				"FORGE_CI_LIVE_IMAGE_PLAN_RUNNER_LABEL":    tc.runner,
				"FORGE_CI_LIVE_IMAGE_PLAN_PUBLISH_IMAGE":   tc.publisher,
			}
			if err := requireRestrictedSignedImagePlanRoute(func(key string) string { return inputs[key] }); (err == nil) != tc.allowed {
				t.Fatalf("restricted signing route error = %v; want allowed %t", err, tc.allowed)
			}
		})
	}
}

func TestResolvedImagePlanTrivyInputs(t *testing.T) {
	const prefix = "FORGE_CI_LIVE_IMAGE_PLAN_TRIVY_"

	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "connected", want: `trivy-db-repository: ""`},
		{name: "mirror", env: map[string]string{"VULN_DB": "registry.example/db:2", "JAVA_DB": "registry.example/java:1"}, want: `trivy-java-db-repository: "registry.example/java:1"`},
		{name: "cache", env: map[string]string{"CACHE_DIR": "/runner data/trivy", "MAX_AGE": "48h"}, want: `trivy-cache-dir: "/runner data/trivy"`},
		{name: "partial mirror", env: map[string]string{"VULN_DB": "registry.example/db:2"}},
		{name: "expression", env: map[string]string{"CACHE_DIR": "/runner/${{ vars.PATH }}", "MAX_AGE": "48h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts, err := resolvedImagePlanTrivyFacts(func(key string) string { return tc.env[strings.TrimPrefix(key, prefix)] })
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected invalid settings to be rejected")
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if rendered := strings.NewReplacer(facts...).Replace(resolvedImagePlanFixture); !strings.Contains(rendered, tc.want) {
				t.Fatalf("rendered fixture is missing %q", tc.want)
			}
		})
	}
}

func TestResolvedImagePlanSigningBoundary(t *testing.T) {
	var fixture struct {
		Jobs map[string]struct {
			Needs     string `yaml:"needs"`
			If        string `yaml:"if"`
			Container string `yaml:"container"`
			Steps     []struct {
				Env map[string]string `yaml:"env"`
				Run string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(resolvedImagePlanFixture), &fixture); err != nil {
		t.Fatal(err)
	}

	sign := fixture.Jobs["sign"]
	if sign.Needs != "images" || sign.If != "${{ 'RENDER_IMAGE_PLAN_SIGN' == 'true' }}" || sign.Container != "RENDER_IMAGE_PLAN_SIGNER" {
		t.Fatal("signing must be opt-in and run in its own pinned job after publication")
	}

	stepsWithKey := 0

	for name, job := range fixture.Jobs {
		for _, step := range job.Steps {
			if step.Env["COSIGN_KEY"] == "" {
				continue
			}

			stepsWithKey++

			if name != "sign" || step.Env["FORGE_CI_COSIGN_TRANSPARENCY"] != "none" || !strings.Contains(step.Run, "forge-ci container release-images sign") {
				t.Fatal("only the release-image signing step may receive the key, with public logging disabled")
			}
		}
	}

	if stepsWithKey != 1 || strings.Count(resolvedImagePlanFixture, "secrets.RELEASE_COSIGN_PRIVATE_KEY") != 1 {
		t.Fatal("fixture did not confine the private key to one step")
	}
}

func imagePlanSHA256(body []byte) string {
	digest := sha256.Sum256(body)

	return hex.EncodeToString(digest[:])
}

// The fixture's policy, executed as the consumer runs it, resolves one
// release image the real engine admits, with no base or cache fields.
func TestResolvedImagePlanPolicy(t *testing.T) {
	var fixture struct {
		Jobs map[string]struct {
			Container string      `yaml:"container"`
			Steps     []probeStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(resolvedImagePlanFixture), &fixture); err != nil {
		t.Fatal(err)
	}

	for _, job := range []string{"policy", "check"} {
		if got := fixture.Jobs[job].Container; got != "${{ vars.CI_IMAGE_BUILDER_JOB_IMAGE }}" {
			t.Errorf("job %s must use the admitted image that provides jq, got %q", job, got)
		}
	}

	var script string

	for _, step := range fixture.Jobs["policy"].Steps {
		if step.ID == "policy" {
			script = step.Run
		}
	}

	if script == "" {
		t.Fatal("missing fixture policy")
	}

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "final"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "final", "Containerfile"), []byte(resolvedImagePlanContainerfile), 0o600); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(dir, "output")
	// Inert collaborator supplies only the opaque native builder identity;
	// execute the actual fixture policy and admit it with the real engine.
	cmd := exec.CommandContext(t.Context(), testBash(t), "--noprofile", "--norc", "-c", "forge-ci() { test \"$*\" = 'container builder-identity' || return 1; printf '%064d\\n' 1; }; "+script)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + testenv.GNUPath(t, "sha256sum") + ":/usr/bin:/bin", "HOME=" + dir, "LC_ALL=C", "IMAGE_REPOSITORY=registry.example/release", "FORGEJO_OUTPUT=" + output}

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("policy: %v: %s", err, out)
	}

	body, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}

	line, ok := strings.CutPrefix(strings.TrimSpace(string(body)), "image-plan=")
	if !ok || strings.Contains(line, "\n") {
		t.Fatalf("unexpected policy output: %s", body)
	}

	plan, err := pipeline.ReadImageBuildPlan(line, "registry.example/release", "v0.0.1")
	if err != nil || len(plan.Builds) != 1 || len(plan.Images) != 1 {
		t.Fatalf("plan: %+v: %v", plan, err)
	}

	image, build := plan.Images[0], plan.Builds[0]
	if path := imageledger.ReleaseImageSBOMPath(image.Flavor, image.Role, "v0.0.1", strings.Repeat("a", 40)); path != "dist/distroless-0.0.1-aaaaaaa-analyzed-container-index-sbom.cyclonedx.json" {
		t.Fatalf("fixture disagrees with the production release image SBOM path: %s", path)
	}

	if image.Role != "distroless" || image.ImageKind != "release" || !image.Scan || image.Archs != "amd64" || build.Platform != "linux/amd64" || build.Context != "final" || build.Target != "selected" || build.BuilderMaterialID == "" || image.CandidateTag != "staging-v0.0.1" || image.FinalTagName != "v0.0.1" {
		t.Fatalf("unexpected release scope: %+v %+v", image, build)
	}
}
