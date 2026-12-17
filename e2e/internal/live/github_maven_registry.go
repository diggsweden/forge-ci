// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// MavenImageEvidence identifies the signature and predicates found for an image.
type MavenImageEvidence struct {
	Signature, SLSA, SBOM bool
}

// MavenEvidence discovers both legacy and OCI 1.1 evidence. A failed cosign
// verification cannot establish absence, even for an unsigned release.
func MavenEvidence(ctx context.Context, ref name.Digest, identity, repository, home string) (MavenImageEvidence, error) {
	var got MavenImageEvidence
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuth(authn.Anonymous)}
	if err := got.inspectLegacy(ref, opts); err != nil {
		return got, err
	}
	if err := got.inspectReferrers(ref, opts); err != nil {
		return got, err
	}

	return got, got.verify(ctx, ref, identity, repository, home)
}

func (e *MavenImageEvidence) inspectLegacy(ref name.Digest, opts []remote.Option) error {
	base := strings.ReplaceAll(ref.DigestStr(), ":", "-")
	for _, suffix := range []string{cosignSignature, cosignAttestation} {
		tag := ref.Context().Tag(base + suffix)
		desc, err := remote.Get(tag, opts...)
		if err != nil {
			if registryNotFound(err) {
				continue
			}

			return err
		}
		if suffix == cosignSignature {
			e.Signature = true

			continue
		}
		img, err := desc.Image()
		if err != nil {
			return err
		}
		if err := e.inspect(img, true); err != nil {
			return err
		}
	}

	return nil
}

func (e *MavenImageEvidence) inspectReferrers(ref name.Digest, opts []remote.Option) error {
	refs, err := remote.Referrers(ref, opts...)
	if err != nil {
		return err
	}
	idx, err := refs.IndexManifest()
	if err != nil {
		return err
	}
	for _, desc := range idx.Manifests {
		img, err := remote.Image(ref.Context().Digest(desc.Digest.String()), opts...)
		if err != nil {
			return err
		}
		if err := e.inspect(img, false); err != nil {
			return err
		}
	}

	return nil
}

func (e *MavenImageEvidence) verify(ctx context.Context, ref name.Digest, identity, repository, home string) error {
	for _, check := range []struct {
		present bool
		kind    string
	}{{e.Signature, ""}, {e.SLSA, "slsaprovenance1"}, {e.SBOM, "cyclonedx"}} {
		if !check.present {
			continue
		}
		cmd := exec.CommandContext(ctx, "cosign")
		if check.kind == "" {
			cmd.Args = append(cmd.Args, "verify")
		} else {
			cmd.Args = append(cmd.Args, "verify-attestation", "--type", check.kind)
		}
		cmd.Args = append(cmd.Args, "--certificate-identity-regexp", identity,
			"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
			"--certificate-github-workflow-repository", repository, ref.Name())
		// In particular, never inherit Docker/GH credentials or registry overrides.
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "DOCKER_CONFIG=" + home, "XDG_RUNTIME_DIR=" + home}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("cosign %s %s %s: %w", cmd.Args[1], check.kind, ref, err)
		}
	}

	return nil
}

func (e *MavenImageEvidence) inspect(img v1.Image, legacy bool) error {
	layers, err := img.Layers()
	if err != nil {
		return err
	}
	if legacy && len(layers) == 0 {
		return fmt.Errorf("empty attestation manifest: %w", ErrVerification)
	}
	for _, layer := range layers {
		media, err := layer.MediaType()
		if err != nil {
			return err
		}
		if !legacy && media != "application/vnd.dsse.envelope.v1+json" &&
			!strings.HasPrefix(string(media), "application/vnd.dev.sigstore.bundle") {
			continue
		}
		if err := e.readLayer(layer); err != nil {
			return err
		}
	}

	return nil
}

func (e *MavenImageEvidence) readLayer(layer v1.Layer) error {
	reader, err := layer.Compressed()
	if err != nil {
		return err
	}
	const limit = 8 << 20
	raw, readErr := io.ReadAll(io.LimitReader(reader, limit+1))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return err
	}
	var bundle struct {
		MessageSignature *struct{} `json:"messageSignature"`
		DSSEEnvelope     *struct {
			Payload []byte `json:"payload"`
		} `json:"dsseEnvelope"`
		Payload []byte `json:"payload"`
	}
	if len(raw) > limit || json.Unmarshal(raw, &bundle) != nil {
		return fmt.Errorf("invalid or oversized Sigstore layer: %w", ErrVerification)
	}
	if bundle.DSSEEnvelope != nil {
		bundle.Payload = bundle.DSSEEnvelope.Payload
	} else if bundle.MessageSignature != nil {
		e.Signature = true

		return nil
	}

	return e.readStatement(bundle.Payload)
}

func (e *MavenImageEvidence) readStatement(payload []byte) error {
	var stmt struct {
		PredicateType string `json:"predicateType"`
	}
	if json.Unmarshal(payload, &stmt) != nil || stmt.PredicateType == "" {
		return fmt.Errorf("invalid DSSE statement: %w", ErrVerification)
	}
	switch stmt.PredicateType {
	case "https://sigstore.dev/cosign/sign/v1":
		e.Signature = true
	case "https://slsa.dev/provenance/v1":
		e.SLSA = true
	case "https://cyclonedx.org/bom":
		e.SBOM = true
	}

	return nil
}
