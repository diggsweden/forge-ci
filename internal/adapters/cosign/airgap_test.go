// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cosign_test

import (
	"bytes"
	"encoding/pem"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/cosign"
	"github.com/diggsweden/forge-ci/internal/domain/release"
)

// offlineSigner uses real Cosign and a throwaway key. The caller must enforce
// network isolation outside the process.
func offlineSigner(t *testing.T) (*cosign.Adapter, string) {
	t.Helper()

	bin := os.Getenv("FORGE_CI_TEST_COSIGN")
	if bin == "" {
		t.Skip("set FORGE_CI_TEST_COSIGN to the absolute path of pinned Cosign")
	}

	require.True(t, filepath.IsAbs(bin))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("COSIGN_PASSWORD", "fixture-only")
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), bin, "generate-key-pair")
	cmd.Dir = dir
	log, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", log)

	return &cosign.Adapter{Bin: bin, Transparency: release.TransparencyNone}, dir
}

func TestOfflineBlobSigning(t *testing.T) {
	signer, dir := offlineSigner(t)
	artifact := filepath.Join(dir, "release.txt")
	bundle := filepath.Join(dir, "release.sigstore.json")

	require.NoError(t, os.WriteFile(artifact, []byte("release fixture\n"), 0o600))

	var diagnostic bytes.Buffer

	err := signer.SignBlob(t.Context(), cosign.SignBlobInput{
		Artifact: artifact, BundlePath: bundle, KeyRef: filepath.Join(dir, "cosign.key"),
	}, &diagnostic)
	require.NoError(t, err, diagnostic.String())
	require.FileExists(t, bundle)

	verify := cosign.VerifyBlobInput{Artifact: artifact, BundlePath: bundle, KeyRef: filepath.Join(dir, "cosign.pub")}

	diagnostic.Reset()
	require.NoError(t, signer.VerifyBlob(t.Context(), verify, &diagnostic), diagnostic.String())
	require.NoError(t, os.WriteFile(artifact, []byte("changed fixture\n"), 0o600))
	diagnostic.Reset()
	require.Error(t, signer.VerifyBlob(t.Context(), verify, &diagnostic), "modified release bytes must not verify")
}

func TestOfflineImageSigning(t *testing.T) {
	signer, dir := offlineSigner(t)
	server := httptest.NewTLSServer(registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true)))
	t.Cleanup(server.Close)

	ca := filepath.Join(dir, "registry-ca.pem")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))
	t.Setenv("SSL_CERT_FILE", ca)

	tag, err := name.NewTag(strings.TrimPrefix(server.URL, "https://") + "/offline/image:fixture")
	require.NoError(t, err)
	opts := []remote.Option{remote.WithContext(t.Context()), remote.WithTransport(server.Client().Transport)}
	require.NoError(t, remote.Write(tag, empty.Image, opts...))
	digest, err := empty.Image.Digest()
	require.NoError(t, err)

	ref := tag.Digest(digest.String())

	var diagnostic bytes.Buffer

	verify := cosign.VerifyImageInput{ImageRef: ref.Name(), KeyRef: filepath.Join(dir, "cosign.pub")}
	require.Error(t, signer.VerifyImage(t.Context(), verify, &diagnostic), "the unsigned digest must not verify")
	diagnostic.Reset()
	require.NoError(t, signer.SignImage(t.Context(), cosign.SignImageInput{
		ImageRef: ref.Name(), KeyRef: filepath.Join(dir, "cosign.key"),
	}, &diagnostic), diagnostic.String())
	diagnostic.Reset()
	require.NoError(t, signer.VerifyImage(t.Context(), verify, &diagnostic), diagnostic.String())

	readBack, err := remote.Head(ref, opts...)
	require.NoError(t, err)
	require.Equal(t, digest, readBack.Digest)
}
