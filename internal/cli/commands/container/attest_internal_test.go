// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/provenance"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

func TestAttestRunnerPlugin_RecordsOnlyExplicitPinnedBuilderDependency(t *testing.T) {
	t.Parallel()

	input := provenance.Input{BuildType: provenance.ContainerBuildType, BuilderID: "https://example.org/builder", SourceURI: "git+https://example.org/source"}

	plain, err := provenance.Predicate(input)
	if err != nil || strings.Contains(string(plain), "builderDependencies") {
		t.Fatalf("no plugin should produce no builder dependency: %s (%v)", plain, err)
	}

	digest := strings.Repeat("a", 64)

	const repository = "ghcr.io/example/runner-k8s-plugin"

	pin := repository + "@sha256:" + digest
	for _, tc := range []struct{ image, kind, file string }{
		{"", "slsaprovenance1", ""},
		{repository + ":latest", "slsaprovenance1", ""},
		{repository + ":latest@sha256:" + digest, "slsaprovenance1", ""},
		{pin, "cyclonedx", ""},
		{pin, "slsaprovenance1", "caller-predicate.json"},
	} {
		if err := recordRunnerPlugin(&input, tc.image, tc.kind, tc.file); err == nil || len(input.BuilderDeps) != 0 {
			t.Fatalf("invalid or ignored plugin input accepted: %+v", tc)
		}
	}

	if err := recordRunnerPlugin(&input, pin, "slsaprovenance1", ""); err != nil {
		t.Fatal(err)
	}

	got, err := provenance.Predicate(input)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`"builderDependencies"`, `"uri": "oci://` + repository + `"`, `"sha256": "` + digest + `"`, `"role": "runner-plugin"`, `"resolvedDependencies": []`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("predicate missing %s: %s", want, got)
		}
	}
}

// TestProvenanceFromEnv_ResolvesForgejoNativeNames pins that the container
// provenance reads the run context through the shared chains: a Forgejo
// runner that sets only its native FORGEJO_* names (no GITHUB_* aliases)
// still yields a source, ref and commit dependency.
func TestProvenanceFromEnv_ResolvesForgejoNativeNames(t *testing.T) {
	env := testenv.New(t)
	env.Setenv("GITHUB_ACTIONS", "true")
	env.Setenv("FORGEJO_ACTIONS", "true")
	env.Setenv("FORGEJO_SERVER_URL", "https://forge.example/")
	env.Setenv("FORGEJO_REPOSITORY", "owner/app")
	env.Setenv("FORGEJO_REF_NAME", "v1.2.3")
	env.Setenv("FORGEJO_SHA", "0123456789abcdef0123456789abcdef01234567")

	got := provenanceFromEnv("forge.example/owner/app@sha256:abc")

	if got.SourceURI != "git+https://forge.example/owner/app" {
		t.Errorf("SourceURI = %q, want the Forgejo-native repository", got.SourceURI)
	}

	if got.Ref != "v1.2.3" {
		t.Errorf("Ref = %q, want v1.2.3", got.Ref)
	}

	if len(got.ResolvedDeps) != 1 {
		t.Fatalf("ResolvedDeps = %+v, want the one source dependency", got.ResolvedDeps)
	}
}
