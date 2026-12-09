// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package consumer_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	domain "github.com/diggsweden/forge-ci/internal/domain/consumer"
)

func TestRenderForkFiles_ForgejoRendersAllWorkflowsAndDefaults(t *testing.T) {
	t.Parallel()

	commit := strings.Repeat("a", 40)
	templates := map[string]string{
		domain.ForkTemplateSignerImage: "paths:\n  - .forgejo/workflows/signer-image.yml\nFORGE_CI_COMMIT_SHA: PIN_FORGE_CI_SHA\nFORGE_CI_REPOSITORY_URL: ${{ forgejo.server_url }}/OWNER/forge-ci\nSIGNER_IMAGE_REPOSITORY: \"\"\n",
		domain.ForkTemplateSelfRelease: "uses: OWNER/forge-ci/.forgejo/workflows/prepare-release.yml@PIN_FORGE_CI_SHA\nforge-ci-repository: https://FORGE_HOST/OWNER/forge-ci.git\nrelease-policy: fork:FIXME\nsigner-image: FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST\ncosign-public-key-sha256: PIN_COSIGN_PUBLIC_KEY_SHA256\n",
		domain.ForkTemplateSelfRuntime: "uses: OWNER/forge-ci/.forgejo/workflows/runtime-images.yml@PIN_FORGE_CI_SHA\nsigner-image: FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST\ngo-build-image: REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST\ncosign-public-key-sha256: PIN_COSIGN_PUBLIC_KEY_SHA256\n",
		domain.ForkTemplateKanikoJob:   "FORGE_CI_REPOSITORY_URL: https://FORGE_HOST/OWNER/forge-ci\nFORGE_CI_COMMIT_SHA: PIN_FORGE_CI_SHA\nKANIKO_JOB_IMAGE: KANIKO_JOB_IMAGE\n",
	}

	signerDigest := strings.Repeat("c", 64)
	goBuildDigest := strings.Repeat("e", 64)
	cosignKeySHA := strings.Repeat("d", 64)

	files, steps, err := domain.RenderForkFiles(domain.ForkInput{
		Forge:                 "forgejo",
		Host:                  "codefloe.com",
		Owner:                 "itiquette",
		Commit:                commit,
		SignerImageRepository: "ghcr.io/itiquette/forge-ci-signer",
		KanikoImageRepository: "ghcr.io/itiquette/forge-ci-kaniko-job",
		SignerImage:           "ghcr.io/itiquette/forge-ci-signer@sha256:" + signerDigest,
		GoBuildImage:          "docker.io/library/golang:1.27.4-trixie@sha256:" + goBuildDigest,
		CosignPublicKeySHA256: cosignKeySHA,
	}, templates)
	require.NoError(t, err)
	require.Len(t, files, 5)
	require.Len(t, steps, 6)
	require.Empty(t, domain.FindForkPlaceholders(files))

	byPath := make(map[string]string, len(files))
	for _, f := range files {
		byPath[f.Path] = f.Content
	}

	require.Contains(t, byPath[domain.DefaultsFile], "forge: forgejo")
	require.Contains(t, byPath[domain.DefaultsFile], "signer-image: ghcr.io/itiquette/forge-ci-signer@sha256:"+signerDigest)
	require.Contains(t, byPath[domain.DefaultsFile], "cosign-public-key-sha256: "+cosignKeySHA)
	require.Contains(t, byPath[".forgejo/workflows/self-signer-image.yml"], ".forgejo/workflows/self-signer-image.yml")
	require.Contains(t, byPath[".forgejo/workflows/self-signer-image.yml"], "SIGNER_IMAGE_REPOSITORY: ghcr.io/itiquette/forge-ci-signer")
	require.Contains(t, byPath[".forgejo/workflows/self-release.yml"], "release-policy: fork:itiquette")
	require.Contains(t, byPath[".forgejo/workflows/self-release.yml"], "signer-image: ghcr.io/itiquette/forge-ci-signer@sha256:"+signerDigest)
	require.Contains(t, byPath[".forgejo/workflows/self-release.yml"], "cosign-public-key-sha256: "+cosignKeySHA)
	require.Contains(t, byPath[".forgejo/workflows/self-runtime-images.yml"], "signer-image: ghcr.io/itiquette/forge-ci-signer@sha256:"+signerDigest)
	require.Contains(t, byPath[".forgejo/workflows/self-runtime-images.yml"], "go-build-image: docker.io/library/golang:1.27.4-trixie@sha256:"+goBuildDigest)
	require.Contains(t, byPath[".forgejo/workflows/self-runtime-images.yml"], "cosign-public-key-sha256: "+cosignKeySHA)
	require.Contains(t, byPath[".forgejo/workflows/self-kaniko-job-image.yml"], "KANIKO_JOB_IMAGE: ghcr.io/itiquette/forge-ci-kaniko-job")
	require.NotContains(t, byPath[".forgejo/workflows/self-signer-image.yml"], "PIN_FORGE_CI_SHA")
	require.Contains(t, strings.Join(steps, "\n"), "mise lock")
	require.NotContains(t, strings.Join(steps, "\n"), "--signer-image")
	require.NotContains(t, strings.Join(steps, "\n"), "--go-build-image")
}

func TestRenderForkFiles_PreservesUnsetGoBuildPlaceholderAndReportsPlaceholders(t *testing.T) {
	t.Parallel()

	commit := strings.Repeat("a", 40)
	templates := map[string]string{
		domain.ForkTemplateSignerImage: "# comment with PIN_FORGE_CI_SHA\nFORGE_CI_COMMIT_SHA: PIN_FORGE_CI_SHA\n",
		domain.ForkTemplateSelfRelease: "# after replacing FORGE_HOST, OWNER and every PIN_*\nsigner-image: FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST\n",
		domain.ForkTemplateSelfRuntime: "go-build-image: REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST\n",
	}

	files, steps, err := domain.RenderForkFiles(domain.ForkInput{
		Forge:  "forgejo",
		Host:   "codefloe.com",
		Owner:  "itiquette",
		Commit: commit,
	}, templates)
	require.NoError(t, err)

	byPath := make(map[string]string, len(files))
	for _, f := range files {
		byPath[f.Path] = f.Content
	}

	require.Contains(t, byPath[".forgejo/workflows/self-runtime-images.yml"], "go-build-image: REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST")

	placeholders := domain.FindForkPlaceholders(files)
	require.Contains(t, placeholders, ".forgejo/workflows/self-runtime-images.yml: PIN_GO_BUILD_DIGEST")
	require.Contains(t, placeholders, ".forgejo/workflows/self-release.yml: PIN_SIGNER_IMAGE_DIGEST")
	require.Contains(t, strings.Join(steps, "\n"), "--signer-image")
	require.Contains(t, strings.Join(steps, "\n"), "--go-build-image")
	require.Contains(t, strings.Join(steps, "\n"), "mise lock")
}

func TestRenderForkFiles_GitLabRendersDefaultsOnly(t *testing.T) {
	t.Parallel()

	checkDigest := strings.Repeat("e", 64)

	files, steps, err := domain.RenderForkFiles(domain.ForkInput{
		Forge:      "gitlab",
		Host:       "gitlab.example.org",
		Owner:      "platform/ci",
		CheckImage: "registry.example.org/platform/check-tools@sha256:" + checkDigest,
	}, nil)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Len(t, steps, 2)
	require.Empty(t, domain.FindForkPlaceholders(files))
	require.Equal(t, domain.DefaultsFile, files[0].Path)

	parsed, err := domain.ParseDefaults([]byte(files[0].Content))
	require.NoError(t, err)
	require.Equal(t, "gitlab", parsed.Forge)
	require.Equal(t, "registry.example.org/platform/check-tools@sha256:"+checkDigest, parsed.CheckImage)
	require.Empty(t, parsed.SignerImage)

	// Without --check-image, the checklist reminds the operator to pin it.
	filesUnpinned, stepsUnpinned, err := domain.RenderForkFiles(domain.ForkInput{
		Forge: "gitlab",
		Host:  "gitlab.example.org",
		Owner: "platform/ci",
	}, nil)
	require.NoError(t, err)
	require.Len(t, stepsUnpinned, 3)
	require.Contains(t, domain.FindForkPlaceholders(filesUnpinned), domain.DefaultsFile+": PIN_IMAGE_DIGEST")
}

func TestRenderForkFiles_RefusesInvalidInputs(t *testing.T) {
	t.Parallel()

	commit := strings.Repeat("b", 40)

	for _, tc := range []struct {
		name string
		in   domain.ForkInput
	}{
		{"unknown forge", domain.ForkInput{Forge: "github", Host: "codefloe.com", Owner: "org", Commit: commit}},
		{"host with scheme", domain.ForkInput{Forge: "forgejo", Host: "https://codefloe.com", Owner: "org", Commit: commit}},
		{"bad commit on forgejo", domain.ForkInput{Forge: "forgejo", Host: "codefloe.com", Owner: "org", Commit: "main"}},
		{"bad cosign sha", domain.ForkInput{Forge: "gitlab", Host: "gitlab.example.org", Owner: "org", CosignPublicKeySHA256: "short"}},
		{"bad go-build-image", domain.ForkInput{Forge: "forgejo", Host: "codefloe.com", Owner: "org", Commit: commit, GoBuildImage: "golang:1.27"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, err := domain.RenderForkFiles(tc.in, nil)
			require.Error(t, err)
		})
	}
}
