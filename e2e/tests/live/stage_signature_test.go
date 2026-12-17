// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func checkCopiedSignature(t *testing.T, image, key string) {
	t.Helper()
	ref, err := name.NewDigest(image, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	ctx := workContext(t)
	check := stageSignatures{ref, key, t.TempDir(), registryOptions(ctx)}
	if err := check.inspect(ctx, suite.session.HTTP().Transport); err != nil {
		t.Fatalf("copied signature for %s: %v", ref, err)
	}
}

type stageSignatures struct {
	ref      name.Digest
	key, dir string
	opts     []remote.Option
}

// remote.Referrers reads one page and silently falls back on an unexpected
// content type. Neither is sufficient evidence that we checked every copy.
type stageReferrerTransport struct{ http.RoundTripper }

func (s stageReferrerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := s.RoundTripper.RoundTrip(req)
	if err != nil || !strings.Contains(req.URL.Path, "/referrers/") {
		return resp, err
	}
	unexpected := resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Type") != string(types.OCIImageIndex)
	if len(resp.Header.Values("Link")) != 0 || unexpected {
		_ = resp.Body.Close()

		return nil, fmt.Errorf("paginated or unexpected referrers response: %w", live.ErrVerification)
	}

	return resp, nil
}

func (s stageSignatures) inspect(ctx context.Context, rt http.RoundTripper) error {
	refs, err := remote.Referrers(s.ref, append(s.opts, remote.WithTransport(stageReferrerTransport{rt}))...)
	if err != nil {
		return err
	}
	index, err := refs.IndexManifest()
	if err != nil {
		return err
	}
	// A registry may serve both the native API and an older fallback index.
	base := strings.ReplaceAll(s.ref.DigestStr(), ":", "-")
	fallback, err := remote.Index(s.ref.Context().Tag(base), s.opts...)
	if err == nil {
		list, listErr := fallback.IndexManifest()
		if listErr != nil {
			return listErr
		}
		index.Manifests = append(index.Manifests, list.Manifests...)
	} else if !stageTagAbsent(err) {
		return err
	}
	found := false
	seen := make(map[v1.Hash]bool)
	for _, desc := range index.Manifests {
		if seen[desc.Digest] {
			continue
		}
		seen[desc.Digest] = true
		img, fetchErr := remote.Get(s.ref.Context().Digest(desc.Digest.String()), s.opts...)
		if fetchErr != nil {
			return fetchErr
		}
		signature, checkErr := s.inspectManifest(ctx, img, false)
		if checkErr != nil {
			return checkErr
		}
		found = found || signature
	}
	legacy, err := remote.Get(s.ref.Context().Tag(base+".sig"), s.opts...)
	if err == nil {
		signature, checkErr := s.inspectManifest(ctx, legacy, true)
		if checkErr != nil {
			return checkErr
		}
		found = found || signature
	} else if !stageTagAbsent(err) {
		return err
	}
	if !found {
		return fmt.Errorf("no recognized Cosign signature: %w", live.ErrVerification)
	}

	return nil
}

func stageTagAbsent(err error) bool {
	var status *transport.Error

	return errors.As(err, &status) && status.StatusCode == http.StatusNotFound
}

func (s stageSignatures) inspectManifest(ctx context.Context, desc *remote.Descriptor, legacy bool) (bool, error) {
	if !desc.MediaType.IsImage() {
		return false, fmt.Errorf("unexpected evidence manifest %s: %w", desc.MediaType, live.ErrVerification)
	}
	img, err := desc.Image()
	if err != nil {
		return false, err
	}
	manifest, err := img.Manifest()
	if err != nil {
		return false, err
	}
	if manifest.Subject == nil && !legacy || manifest.Subject != nil && manifest.Subject.Digest.String() != s.ref.DigestStr() {
		return false, fmt.Errorf("missing or wrong OCI subject on %s: %w", desc.Digest, live.ErrVerification)
	}
	found := false
	for _, layer := range manifest.Layers {
		if _, ok := layer.Annotations["dev.sigstore.cosign/bundle"]; ok {
			return false, fmt.Errorf("embedded Rekor bundle: %w", live.ErrVerification)
		}
		raw, readErr := readStageLayer(img, layer.Digest)
		if readErr != nil {
			return false, readErr
		}
		signature, checkErr := s.verifyLayer(ctx, layer, raw)
		if checkErr != nil {
			return false, fmt.Errorf("layer %s: %w", layer.Digest, checkErr)
		}
		found = found || signature
	}

	return found, nil
}

func readStageLayer(img v1.Image, digest v1.Hash) ([]byte, error) {
	layer, err := img.LayerByDigest(digest)
	if err != nil {
		return nil, err
	}
	reader, err := layer.Compressed()
	if err != nil {
		return nil, err
	}
	const limit = 8 << 20
	raw, readErr := io.ReadAll(io.LimitReader(reader, limit+1))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("oversized signature layer: %w", live.ErrVerification)
	}

	return raw, nil
}

// Verify the exact bytes inspected for log entries. Registry-wide verification
// can succeed on another signature and does not authenticate this layer.
func (s stageSignatures) verifyLayer(ctx context.Context, layer v1.Descriptor, raw []byte) (bool, error) {
	path := filepath.Join(s.dir, "layer.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return false, err
	}
	if layer.MediaType == "application/vnd.dev.cosign.simplesigning.v1+json" {
		var payload struct {
			Critical struct {
				Type  string `json:"type"`
				Image struct {
					Digest string `json:"docker-manifest-digest"`
				} `json:"image"`
			} `json:"critical"`
		}
		sig := layer.Annotations["dev.cosignproject.cosign/signature"]
		if json.Unmarshal(raw, &payload) != nil || payload.Critical.Type != "cosign container image signature" ||
			payload.Critical.Image.Digest != s.ref.DigestStr() || sig == "" {
			return false, fmt.Errorf("invalid legacy signature or subject: %w", live.ErrVerification)
		}
		sigPath := filepath.Join(s.dir, "signature")
		if err := os.WriteFile(sigPath, []byte(sig), 0o600); err != nil {
			return false, err
		}

		return s.verify(ctx, "verify-blob", "--signature", sigPath, path)
	}
	if !strings.HasPrefix(string(layer.MediaType), "application/vnd.dev.sigstore.bundle") {
		return false, fmt.Errorf("unexpected signature format %s: %w", layer.MediaType, live.ErrVerification)
	}
	var bundle struct {
		Material *struct {
			// ProtoJSON accepts both the JSON and original proto field names.
			Entries      []json.RawMessage `json:"tlogEntries"`
			ProtoEntries []json.RawMessage `json:"tlog_entries"`
		} `json:"verificationMaterial"`
		Message  *struct{} `json:"messageSignature"`
		Envelope *struct {
			Payload []byte `json:"payload"`
		} `json:"dsseEnvelope"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return false, err
	}
	if bundle.Material == nil || (bundle.Message == nil) == (bundle.Envelope == nil) {
		return false, fmt.Errorf("unrecognized Sigstore bundle: %w", live.ErrVerification)
	}
	if len(bundle.Material.Entries) != 0 || len(bundle.Material.ProtoEntries) != 0 {
		return false, fmt.Errorf("embedded transparency-log entries: %w", live.ErrVerification)
	}
	if bundle.Message != nil {
		image, err := remote.Get(s.ref, s.opts...)
		if err != nil {
			return false, err
		}
		manifest := filepath.Join(s.dir, "manifest.json")
		if err := os.WriteFile(manifest, image.Manifest, 0o600); err != nil {
			return false, err
		}

		return s.verify(ctx, "verify-blob", "--bundle", path, manifest)
	}
	var statement struct {
		PredicateType string `json:"predicateType"`
	}
	if err := json.Unmarshal(bundle.Envelope.Payload, &statement); err != nil {
		return false, err
	}
	const predicate = "https://sigstore.dev/cosign/sign/v1"
	if statement.PredicateType != predicate {
		return false, nil
	}

	return s.verify(ctx, "verify-blob-attestation", "--bundle", path, "--type", predicate,
		"--check-claims=true", "--digestAlg", "sha256", "--digest", strings.TrimPrefix(s.ref.DigestStr(), "sha256:"))
}

func (s stageSignatures) verify(ctx context.Context, verb string, args ...string) (bool, error) {
	cmd := exec.CommandContext(ctx, "cosign", verb, "--key", s.key, "--insecure-ignore-tlog")
	cmd.Args = append(cmd.Args, args...)
	cmd.Env = []string{"HOME=" + s.dir, "DOCKER_CONFIG=" + s.dir}
	// Cosign diagnostics may quote untrusted content from the registry.
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("cosign %s for copied signature: %w", verb, err)
	}

	return true, nil
}
