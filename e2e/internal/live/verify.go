// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// VerifyCosignBlob verifies a signed release blob using the external `cosign`
// binary — the exact black-box verification a real consumer runs.
func VerifyCosignBlob(ctx context.Context, artifactPath, bundlePath, publicKeyPath string) error {
	args := []string{"verify-blob", "--bundle", bundlePath}
	if publicKeyPath != "" {
		args = append(args, "--key", publicKeyPath, "--new-bundle-format", "--insecure-ignore-tlog")
	}

	args = append(args, artifactPath)

	// #nosec G204 -- external cosign verification is the explicit black-box boundary.
	out, err := exec.CommandContext(ctx, "cosign", args...).CombinedOutput()
	if err != nil {
		// The consecutive-release controls distinguish a signature refusal
		// from a tool failure. Never echo the rest of the supplied evidence.
		const refusal = "failed to verify signature"
		if bytes.Contains(out, []byte(refusal)) {
			return fmt.Errorf("cosign verify-blob %s: %w: %s", filepath.Base(artifactPath), err, refusal)
		}

		return fmt.Errorf("cosign verify-blob %s: %w", filepath.Base(artifactPath), err)
	}

	return nil
}

// VerifyCosignBlobKeyless verifies a signed release blob using keyless OIDC
// identity against either public Sigstore or a lab Fulcio CA root.
func VerifyCosignBlobKeyless(ctx context.Context, artifactPath, bundlePath, oidcIssuer, identityRegexp, fulcioCAFile string) error {
	args := []string{
		"verify-blob",
		"--bundle", bundlePath,
		"--certificate-oidc-issuer", oidcIssuer,
		"--certificate-identity-regexp", identityRegexp,
		artifactPath,
	}

	// #nosec G204 -- external cosign verification is the explicit black-box boundary.
	cmd := exec.CommandContext(ctx, "cosign", args...)
	if fulcioCAFile != "" {
		cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+fulcioCAFile)
	}

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cosign keyless verify-blob %s: %w", filepath.Base(artifactPath), err)
	}

	return nil
}

// VerifyCosignImage verifies an OCI image signature via `cosign verify`.
func VerifyCosignImage(ctx context.Context, imageRef, publicKeyPath string) error {
	args := []string{"verify"}
	if publicKeyPath != "" {
		args = append(args, "--key", publicKeyPath, "--insecure-ignore-tlog")
	}

	args = append(args, imageRef)

	// #nosec G204 -- external cosign verification is the explicit black-box boundary.
	if err := exec.CommandContext(ctx, "cosign", args...).Run(); err != nil {
		return fmt.Errorf("cosign verify %s: %w", imageRef, err)
	}

	return nil
}

// VerifyCosignAttestation verifies an OCI attestation predicate (e.g.
// slsaprovenance or cyclonedx) via `cosign verify-attestation`.
func VerifyCosignAttestation(ctx context.Context, imageRef, predicateType, publicKeyPath string) ([]byte, error) {
	args := []string{"verify-attestation", "--type", predicateType}
	if publicKeyPath != "" {
		args = append(args, "--key", publicKeyPath, "--insecure-ignore-tlog")
	}

	args = append(args, imageRef)

	// #nosec G204 -- external cosign verification is the explicit black-box boundary.
	out, err := exec.CommandContext(ctx, "cosign", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("cosign verify-attestation (%s) %s: %w", predicateType, imageRef, err)
	}

	return out, nil
}

// VerifyFileSHA256 checks that a local file matches an expected hex SHA-256 digest.
func VerifyFileSHA256(path, expectedHex string) error {
	// #nosec G304 -- path is an explicit downloaded release asset in temp dir.
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])

	if !strings.EqualFold(got, strings.TrimSpace(expectedHex)) {
		return fmt.Errorf("sha256 mismatch for %s (got %s, want %s): %w", filepath.Base(path), got, expectedHex, ErrVerification)
	}

	return nil
}

// DownloadReleaseAsset uses client (default http.DefaultClient) for anonymous
// reads. Private assets carry their own provider-bound read operation.
func DownloadReleaseAsset(ctx context.Context, client *http.Client, asset ReleaseAsset, dstDir string) (string, error) {
	if !filepath.IsLocal(asset.Name) || filepath.Base(asset.Name) != asset.Name || asset.Name == "." {
		return "", fmt.Errorf("invalid release asset name %q: %w", asset.Name, ErrVerification)
	}
	if asset.private != nil {
		return asset.private.download(ctx, asset, dstDir)
	}
	if client == nil {
		client = http.DefaultClient
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, http.NoBody)
	if err != nil || req.URL.User != nil {
		return "", fmt.Errorf("invalid release asset URL: %w", ErrVerification)
	}

	anonymous := *client
	anonymous.Jar = nil
	resp, err := anonymous.Do(req)
	if err != nil {
		return "", fmt.Errorf("download asset %s: %w", asset.Name, ErrVerification)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download asset %s HTTP %d: %w", asset.Name, resp.StatusCode, ErrHTTPStatus)
	}

	return saveAsset(resp.Body, asset, dstDir)
}

func saveAsset(body io.Reader, asset ReleaseAsset, dstDir string) (string, error) {
	root, err := os.OpenRoot(dstDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()

	base := filepath.Base(asset.Name)
	const limit = 64 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	if len(data) == 0 || len(data) > limit || asset.Size > 0 && asset.Size != int64(len(data)) {
		return "", fmt.Errorf("invalid size for %s: %d bytes: %w", base, len(data), ErrVerification)
	}

	if err := root.WriteFile(base, data, 0o600); err != nil {
		return "", err
	}

	return filepath.Join(dstDir, base), nil
}

// ResolveOCIDigest resolves an OCI reference to its immutable digest using
// go-containerregistry without importing any forge-ci internals.
func ResolveOCIDigest(ctx context.Context, refStr string, opts ...remote.Option) (string, error) {
	ref, err := name.ParseReference(refStr)
	if err != nil {
		return "", fmt.Errorf("parse OCI reference %q: %w", refStr, err)
	}

	desc, err := remote.Head(ref, append(opts, remote.WithContext(ctx))...)
	if err != nil {
		return "", fmt.Errorf("HEAD %s: %w", refStr, err)
	}

	return desc.Digest.String(), nil
}
