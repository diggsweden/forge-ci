// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"io"

	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
)

type runtimePromotionRegistry interface {
	SignerManifestRegistry
	imageledger.Registry
}

// RuntimePublicationPromoteInput binds the verified index to its source commit
// and trusted verification identity (Cosign public key or OIDC keyless identity).
type RuntimePublicationPromoteInput struct {
	PlanPath                     string
	Target                       string
	PublicationBranch            string
	AliasPolicy                  string
	PublicationRef               string
	ReleaseTag                   string
	Weekly                       bool
	Channel                      string
	BuildStamp                   string
	Manifest                     SignerImageAssembleInput
	PublicKey                    string
	Keyless                      bool
	CertIdentityRegexp           string
	CertOIDCIssuer               string
	CertGitHubWorkflowRepository string
}

func validateRuntimePromoteInputs(registry runtimePromotionRegistry, verifier imageEvidenceVerifier, in RuntimePublicationPromoteInput) error {
	if registry == nil || verifier == nil {
		return fmt.Errorf("runtime promotion requires registry and verifier: %w", errs.ErrUsage)
	}

	if !in.Keyless && in.PublicKey == "" {
		return fmt.Errorf("runtime promotion requires trusted public key or keyless identity: %w", errs.ErrUsage)
	}

	return nil
}

func checkRuntimeBranchFreshness(ctx context.Context, source provider.BranchHeadResolver, in RuntimePublicationPromoteInput, branch string) error {
	head, err := source.BranchHead(ctx, in.Manifest.ServerURL, in.Manifest.Repository, branch)
	if err != nil {
		return err
	}

	if head != in.Manifest.SourceSHA {
		return fmt.Errorf("refusing stale runtime publication: %s no longer matches the source commit: %w", branch, errs.ErrValidation)
	}

	return nil
}

// PromoteRuntimePublication verifies the native index and every signature and
// attestation before checking the publication branch immediately before the tag write.
// The sha tag remains the existing convenience pointer; the returned digest ref
// is the immutable consumer pin. A copy failure is never blindly retried here.
func PromoteRuntimePublication(ctx context.Context, registry runtimePromotionRegistry, verifier imageEvidenceVerifier, source provider.BranchHeadResolver, out io.Writer, in RuntimePublicationPromoteInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if err := validateRuntimePromoteInputs(registry, verifier, in); err != nil {
		return "", err
	}

	branch, err := domaincontainer.RuntimePublicationBranch(in.PublicationBranch)
	if err != nil {
		return "", err
	}

	finals, checkBranchHead, err := runtimePromotionDestinations(in, branch)
	if err != nil {
		return "", err
	}

	if checkBranchHead && source == nil {
		return "", fmt.Errorf("runtime branch promotion requires source branch reader: %w", errs.ErrUsage)
	}

	meta, _, err := verifyRuntimePromotionInput(ctx, registry, verifier, out, in)
	if err != nil {
		return "", err
	}

	if checkBranchHead {
		if err := checkRuntimeBranchFreshness(ctx, source, in, branch); err != nil {
			return "", err
		}
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	for _, destination := range finals {
		if err := promoteRuntimeTag(ctx, registry, meta, destination); err != nil {
			return "", err
		}

		if err := verifyRuntimePromotedBytes(ctx, registry, destination, meta.Digest); err != nil {
			return "", err
		}
	}

	return meta.Ref, nil
}

func verifyRuntimePromotionInput(ctx context.Context, registry SignerManifestRegistry, verifier imageEvidenceVerifier, out io.Writer, in RuntimePublicationPromoteInput) (SignerImageMetadata, string, error) {
	in.Manifest, _ = runtimeSourceManifest(in.Manifest)

	derived, err := deriveSignerImageManifest(in.Manifest)
	if err != nil {
		return SignerImageMetadata{}, "", err
	}

	meta, err := runtimeIndexMetadata(in.Manifest.LayoutsDir, derived)
	if err != nil {
		return meta, "", err
	}

	if err := verifyRuntimeIndex(ctx, registry, meta.Ref, in.Manifest); err != nil {
		return meta, "", err
	}

	if err := verifyRuntimeImageEvidence(ctx, verifier, out, in, derived, meta.Ref); err != nil {
		return meta, "", err
	}

	return meta, derived.ImageRepository + ":sha-" + in.Manifest.SourceSHA, nil
}

func verifyRuntimePromotedBytes(ctx context.Context, registry RawManifestRegistry, final, expected string) error {
	body, err := registry.Manifest(ctx, final)
	if err != nil {
		return err
	}

	digest, err := digestRawManifest(body, final)
	if err != nil {
		return err
	}

	if digest != expected {
		return fmt.Errorf("promoted runtime index bytes do not match the signed digest: %w", errs.ErrValidation)
	}

	return nil
}

func runtimeImageVerifyRequest(in RuntimePublicationPromoteInput, ref string) domaincontainer.ImageVerifyRequest {
	return domaincontainer.ImageVerifyRequest{
		ImageRef:                     ref,
		Keyless:                      in.Keyless,
		CertIdentityRegexp:           in.CertIdentityRegexp,
		CertOIDCIssuer:               in.CertOIDCIssuer,
		CertGitHubWorkflowRepository: in.CertGitHubWorkflowRepository,
		KeyRef:                       in.PublicKey,
	}
}

func runtimeAttestationVerifyRequest(in RuntimePublicationPromoteInput, ref, predicateType string) domaincontainer.AttestationVerifyRequest {
	return domaincontainer.AttestationVerifyRequest{
		ImageRef:                     ref,
		PredicateType:                predicateType,
		Keyless:                      in.Keyless,
		CertIdentityRegexp:           in.CertIdentityRegexp,
		CertOIDCIssuer:               in.CertOIDCIssuer,
		CertGitHubWorkflowRepository: in.CertGitHubWorkflowRepository,
		KeyRef:                       in.PublicKey,
	}
}

func verifyRuntimeImageEvidence(ctx context.Context, verifier imageEvidenceVerifier, out io.Writer, in RuntimePublicationPromoteInput, derived signerImageManifestDerived, ref string) error {
	if err := verifier.VerifyImage(ctx, runtimeImageVerifyRequest(in, ref), out); err != nil {
		return err
	}

	if err := verifier.VerifyAttestation(ctx, runtimeAttestationVerifyRequest(in, ref, domaincontainer.PredicateTypeSLSAProvenance1), out); err != nil {
		return err
	}

	for _, arch := range derived.Archs {
		child, err := runtimeNativeRef(in.Manifest.LayoutsDir, arch, derived.ImageRepository, derived.Name, derived.ManifestTag)
		if err != nil {
			return err
		}

		if err := verifier.VerifyImage(ctx, runtimeImageVerifyRequest(in, child), out); err != nil {
			return err
		}

		if err := verifier.VerifyAttestation(ctx, runtimeAttestationVerifyRequest(in, child, domaincontainer.PredicateTypeCycloneDX), out); err != nil {
			return err
		}
	}

	return nil
}

func promoteRuntimeTag(ctx context.Context, registry imageledger.Registry, meta SignerImageMetadata, final string) error {
	if err := registry.CopyTag(ctx, meta.Ref, final); err != nil {
		return err
	}

	digest, err := registry.ResolveDigest(ctx, final)
	if err != nil {
		return err
	}

	if digest != meta.Digest {
		return fmt.Errorf("promoted runtime tag does not serve the signed index digest: %w", errs.ErrValidation)
	}

	return nil
}
