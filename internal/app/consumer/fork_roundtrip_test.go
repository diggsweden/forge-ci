// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package consumer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	appconsumer "github.com/diggsweden/forge-ci/internal/app/consumer"
	"github.com/diggsweden/forge-ci/internal/app/releasesetup"
	domain "github.com/diggsweden/forge-ci/internal/domain/consumer"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
)

func TestForkSetupAndConsumerInit_ForgejoRoundTrip(t *testing.T) {
	t.Parallel()

	forkDir := t.TempDir()
	require.NoError(t, os.CopyFS(filepath.Join(forkDir, "examples", "forgejo"), os.DirFS(filepath.Join(repoExamples, "forgejo"))))

	commit := strings.Repeat("a", 40)
	signerImage := "ghcr.io/itiquette/forge-ci-signer@sha256:" + strings.Repeat("b", 64)
	cosignKeySHA := strings.Repeat("c", 64)

	forkRes, err := releasesetup.SetupFork(releasesetup.ForkSetupInput{
		Root: forkDir,
		Fork: domain.ForkInput{
			Forge:                 "forgejo",
			Host:                  "codefloe.com",
			Owner:                 "itiquette",
			Commit:                commit,
			KanikoImageRepository: "ghcr.io/itiquette/forge-ci-kaniko-job",
			SignerImage:           signerImage,
			CosignPublicKeySHA256: cosignKeySHA,
		},
	})
	require.NoError(t, err)
	require.Len(t, forkRes.Written, 5)

	for _, rel := range forkRes.Written {
		raw := mustReadFile(t, filepath.Join(forkDir, filepath.FromSlash(rel)))
		assertValidYAML(t, rel, raw)
		require.NotContains(t, raw, "PIN_FORGE_CI_SHA")
		require.NotContains(t, raw, "FORGE_HOST")
		require.NotContains(t, raw, "fork:FIXME")
	}

	// Security invariant: signer-image and kaniko-job-image remain standalone (never workflow_call).
	for _, standalone := range []string{".forgejo/workflows/self-signer-image.yml", ".forgejo/workflows/self-kaniko-job-image.yml"} {
		raw := mustReadFile(t, filepath.Join(forkDir, filepath.FromSlash(standalone)))
		require.NotContains(t, raw, "workflow_call")
	}

	defaultsRaw := mustReadFile(t, filepath.Join(forkDir, filepath.FromSlash(domain.DefaultsFile)))
	parsedDefaults, err := domain.ParseDefaults([]byte(defaultsRaw))
	require.NoError(t, err)
	require.Equal(t, "forgejo", parsedDefaults.Forge)
	require.Equal(t, signerImage, parsedDefaults.SignerImage)
	require.Equal(t, cosignKeySHA, parsedDefaults.CosignPublicKeySHA256)

	consumerDir := newGoConsumerDir(t, "example.org/demo-cli")

	initRes, err := appconsumer.Init(context.Background(), appconsumer.InitInput{
		Checkout: fakeCheckout{
			tags:     []string{"v0.96.0-itiquette.1"},
			commit:   commit,
			origin:   "https://codefloe.com/itiquette/forge-ci.git",
			defaults: defaultsRaw,
		},
		Dir:     consumerDir,
		Example: "go-cli",
	})
	require.NoError(t, err)
	require.Equal(t, provider.ForgeForgejo, initRes.Forge)
	require.True(t, initRes.Defaults)

	releaseWF := mustReadFile(t, filepath.Join(consumerDir, ".forgejo", "workflows", "release-workflow.yml"))
	assertValidYAML(t, "release-workflow.yml", releaseWF)
	require.Contains(t, releaseWF, "https://codefloe.com/itiquette/forge-ci")
	require.Contains(t, releaseWF, commit)
	require.Contains(t, releaseWF, signerImage)
	require.Contains(t, releaseWF, cosignKeySHA)
	assertNoRemainingTokens(t, releaseWF, "PIN_SIGNER_IMAGE_DIGEST", "PIN_COSIGN_PUBLIC_KEY_SHA256", "PIN_FORGE_CI_SHA", "FORGE_HOST", "OWNER/forge-ci")
}

func TestForkSetupAndConsumerInit_GitLabRoundTrip(t *testing.T) {
	t.Parallel()

	forkDir := t.TempDir()
	commit := strings.Repeat("d", 40)
	checkImage := "registry.example.org/platform/check-tools@sha256:" + strings.Repeat("e", 64)

	forkRes, err := releasesetup.SetupFork(releasesetup.ForkSetupInput{
		Root: forkDir,
		Fork: domain.ForkInput{
			Forge:      "gitlab",
			Host:       "gitlab.example.org",
			Owner:      "platform/ci",
			CheckImage: checkImage,
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{domain.DefaultsFile}, forkRes.Written)

	defaultsRaw := mustReadFile(t, filepath.Join(forkDir, filepath.FromSlash(domain.DefaultsFile)))
	assertValidYAML(t, domain.DefaultsFile, defaultsRaw)

	parsedDefaults, err := domain.ParseDefaults([]byte(defaultsRaw))
	require.NoError(t, err)
	require.Equal(t, "gitlab", parsedDefaults.Forge)
	require.Equal(t, checkImage, parsedDefaults.CheckImage)

	consumerDir := newGoConsumerDir(t, "example.org/demo-cli")

	initRes, err := appconsumer.Init(context.Background(), appconsumer.InitInput{
		Checkout: fakeCheckout{
			tags:     []string{"v0.96.0-ci.1"},
			commit:   commit,
			origin:   "https://gitlab.example.org/platform/ci/forge-ci.git",
			defaults: defaultsRaw,
		},
		Dir:     consumerDir,
		Example: "go-cli",
	})
	require.NoError(t, err)
	require.Equal(t, provider.ForgeGitLab, initRes.Forge)
	require.True(t, initRes.Defaults)

	pipeline := mustReadFile(t, filepath.Join(consumerDir, ".gitlab-ci.yml"))
	assertValidYAML(t, ".gitlab-ci.yml", pipeline)
	require.Contains(t, pipeline, "server-url: https://gitlab.example.org")
	require.Contains(t, pipeline, "gitlab.example.org/platform/ci/forge-ci")
	require.Contains(t, pipeline, commit)
	require.Contains(t, pipeline, checkImage)
	assertNoRemainingTokens(t, pipeline, "PIN_FORGE_CI_SHA", "PIN_IMAGE_DIGEST", "gitlab.example.com")
}

func TestForkSetupAndConsumerInit_GitHubRoundTrip(t *testing.T) {
	t.Parallel()

	commit := strings.Repeat("f", 40)
	consumerDir := newGoConsumerDir(t, "github.com/acme/demo-cli")

	initRes, err := appconsumer.Init(context.Background(), appconsumer.InitInput{
		Checkout: fakeCheckout{
			tags:   []string{"v0.96.0-acme.1"},
			commit: commit,
			origin: "https://github.com/acme/forge-ci.git",
		},
		Dir:     consumerDir,
		Example: "go-cli",
	})
	require.NoError(t, err)
	require.Equal(t, provider.ForgeGitHub, initRes.Forge)
	require.False(t, initRes.Defaults)

	releaseWF := mustReadFile(t, filepath.Join(consumerDir, ".github", "workflows", "release-workflow.yml"))
	assertValidYAML(t, "release-workflow.yml", releaseWF)
	require.Contains(t, releaseWF, "acme/forge-ci/")
	require.Contains(t, releaseWF, commit)
	require.NotContains(t, releaseWF, "diggsweden/forge-ci/")
	assertNoRemainingTokens(t, releaseWF, "PIN_FORGE_CI_SHA")
}

func assertNoRemainingTokens(t *testing.T, content string, forbidden ...string) {
	t.Helper()

	remaining := domain.Remaining(content)
	for _, ph := range remaining {
		for _, bad := range forbidden {
			require.NotEqual(t, bad, ph.Token, "unexpected remaining placeholder %q on line %d", ph.Token, ph.Line)
		}
	}
}

func newGoConsumerDir(t *testing.T, module string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+module+"\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600))

	return dir
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(data)
}

func assertValidYAML(t *testing.T, name, content string) {
	t.Helper()

	var doc any
	require.NoError(t, yaml.Unmarshal([]byte(content), &doc), "invalid YAML in %s", name)
}
