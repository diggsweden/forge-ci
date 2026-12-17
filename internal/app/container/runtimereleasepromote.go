// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
	"github.com/diggsweden/forge-ci/internal/domain/provenance"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/domain/version"
)

type runtimeReleaseHistory interface {
	CommitParents(ctx context.Context, commitSHA string) ([]string, error)
	ChangedPaths(ctx context.Context, fromSHA, toSHA string) ([]string, error)
}

// RuntimeReleasePromoteInput promotes already-built, signed runtime images
// from a release-request commit (SourceSHA) to a final release tag (ReleaseTag)
// on ReleaseSHA without rebuilding container layers.
type RuntimeReleasePromoteInput struct {
	RosterFile                   string
	Platforms                    string // Same linux/<arch> selection as the build; empty requires the full roster.
	Target                       string
	Namespace                    string
	SourceSHA                    string
	ReleaseSHA                   string
	ReleaseTag                   string
	AliasPolicy                  string
	SkipVerify                   bool
	PublicKey                    string
	Keyless                      bool
	CertIdentityRegexp           string
	CertOIDCIssuer               string
	CertGitHubWorkflowRepository string
}

// PromoteRuntimeRelease proves that ReleaseSHA differs from SourceSHA only in
// release metadata, verifies the existing signed runtime image digest(s) for
// SourceSHA, and promotes those exact digests to ReleaseTag and its aliases.
func PromoteRuntimeRelease(ctx context.Context, registry runtimePromotionRegistry, verifier imageEvidenceVerifier, history runtimeReleaseHistory, out io.Writer, in RuntimeReleasePromoteInput) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := validateRuntimeReleasePromoteInput(registry, verifier, history, in); err != nil {
		return nil, err
	}

	if err := verifyRuntimeReleaseMetadataDiff(ctx, history, in); err != nil {
		return nil, err
	}

	images, err := selectRuntimeReleaseTargets(ctx, in)
	if err != nil {
		return nil, err
	}

	sourceTag := runtimeReleaseSourceTag(in.AliasPolicy, in.SourceSHA)
	promoted := make([]string, 0, len(images))

	for _, img := range images {
		ref, err := resolveRuntimeReleaseTarget(ctx, registry, verifier, out, in, img, sourceTag)
		if err != nil {
			return nil, err
		}

		promoted = append(promoted, ref)
	}

	// Refuse a conflicting version anywhere in the roster before writing.
	for _, ref := range promoted {
		repo, digest, _ := strings.Cut(ref, "@")
		if _, err := imageledger.CheckImmutableTag(ctx, registry, repo+":"+in.ReleaseTag, digest); err != nil {
			return nil, err
		}
	}

	for _, ref := range promoted {
		if err := promoteRuntimeReleaseTags(ctx, registry, ref, in.ReleaseTag); err != nil {
			return nil, err
		}
	}

	return promoted, nil
}

func verifyRuntimeReleaseMetadataDiff(ctx context.Context, history runtimeReleaseHistory, in RuntimeReleasePromoteInput) error {
	if in.SourceSHA == in.ReleaseSHA {
		return nil
	}

	parents, err := history.CommitParents(ctx, in.ReleaseSHA)
	if err != nil {
		return fmt.Errorf("read runtime release parents: %w", err)
	}

	if len(parents) != 1 || parents[0] != in.SourceSHA {
		return fmt.Errorf("runtime release must be the request commit or its direct single-parent child: %w", errs.ErrValidation)
	}

	changed, err := history.ChangedPaths(ctx, in.SourceSHA, in.ReleaseSHA)
	if err != nil {
		return fmt.Errorf("runtime release promotion diff %s..%s: %w", in.SourceSHA, in.ReleaseSHA, err)
	}

	return requireReleaseMetadataOnlyDiff(changed)
}

func validateRuntimeReleasePromoteDeps(registry runtimePromotionRegistry, verifier imageEvidenceVerifier, history runtimeReleaseHistory, in RuntimeReleasePromoteInput) error {
	if registry == nil {
		return fmt.Errorf("runtime release promotion requires registry: %w", errs.ErrUsage)
	}

	if !in.SkipVerify && verifier == nil {
		return fmt.Errorf("runtime release promotion requires signature verifier: %w", errs.ErrUsage)
	}

	if !in.SkipVerify && !in.Keyless && in.PublicKey == "" {
		return fmt.Errorf("runtime release promotion requires trusted public key or keyless identity: %w", errs.ErrUsage)
	}

	if in.SourceSHA != in.ReleaseSHA && history == nil {
		return fmt.Errorf("runtime release promotion requires diff checker when source and release commits differ: %w", errs.ErrUsage)
	}

	return nil
}

func validateRuntimeReleasePromoteInput(registry runtimePromotionRegistry, verifier imageEvidenceVerifier, history runtimeReleaseHistory, in RuntimeReleasePromoteInput) error {
	if err := validateRuntimeReleasePromoteDeps(registry, verifier, history, in); err != nil {
		return err
	}

	if in.RosterFile == "" || in.Namespace == "" {
		return fmt.Errorf("runtime release promotion requires roster and image-namespace: %w", errs.ErrUsage)
	}

	if !domaincontainer.ValidRepositoryName(strings.TrimRight(in.Namespace, "/") + "/runtime") {
		return fmt.Errorf("invalid runtime release namespace: %w", errs.ErrValidation)
	}

	if !domaingit.ValidCommitSHA(in.SourceSHA) || !domaingit.ValidCommitSHA(in.ReleaseSHA) {
		return fmt.Errorf("runtime release promotion requires full source and release commit SHAs: %w", errs.ErrValidation)
	}

	if _, ok := version.ParseSemverTag(in.ReleaseTag); !ok || strings.Contains(in.ReleaseTag, "+") {
		return fmt.Errorf("runtime release promotion requires a semantic release tag: %w", errs.ErrValidation)
	}

	switch in.AliasPolicy {
	case "", "github", "forgejo", "gitlab":
		return nil
	default:
		return fmt.Errorf("unknown runtime alias policy %q: %w", in.AliasPolicy, errs.ErrInvalidConfig)
	}
}

func requireReleaseMetadataOnlyDiff(changed []string) error {
	for _, name := range changed {
		if name != "CHANGELOG.md" {
			return fmt.Errorf("refusing runtime release promotion: release commit modified non-metadata path %q (rebuild required): %w", name, errs.ErrValidation)
		}
	}

	return nil
}

func selectRuntimeReleaseTargets(ctx context.Context, in RuntimeReleasePromoteInput) ([]domaincontainer.RuntimeImage, error) {
	if in.Platforms == "" {
		in.Platforms = "linux/amd64,linux/arm64"
	}

	images, archs, err := loadRuntimeRosterAndArchs(ctx, RuntimePublicationInput{RosterFile: in.RosterFile, Platforms: in.Platforms})
	if err != nil {
		return nil, err
	}

	plan, err := domaincontainer.PlanRuntimeImages(images, archs)
	if err != nil {
		return nil, err
	}

	if in.Target == "" {
		return plan.Images, nil
	}

	for _, img := range plan.Images {
		if img.Target == in.Target {
			return []domaincontainer.RuntimeImage{img}, nil
		}
	}

	return nil, fmt.Errorf("unknown or unselected runtime target %q: %w", in.Target, errs.ErrValidation)
}

func runtimeReleaseSourceTag(aliasPolicy, sourceSHA string) string {
	if aliasPolicy == "github" {
		return domaincontainer.RuntimeSHATagPrefix + provider.ShortSHA(sourceSHA)
	}

	return domaincontainer.RuntimeSHATagPrefix + sourceSHA
}

func runtimeReleaseDestTags(releaseTag string) []string {
	tags := []string{releaseTag}
	for _, alias := range version.ReleaseAliases(releaseTag, releaseTag) {
		if !slices.Contains(tags, alias) {
			tags = append(tags, alias)
		}
	}

	return tags
}

func resolveRuntimeReleaseTarget(ctx context.Context, registry runtimePromotionRegistry, verifier imageEvidenceVerifier, out io.Writer, in RuntimeReleasePromoteInput, img domaincontainer.RuntimeImage, sourceTag string) (string, error) {
	repo := strings.TrimRight(in.Namespace, "/") + "/" + img.Name
	sourceRef := repo + ":" + sourceTag

	digest, err := registry.ResolveDigest(ctx, sourceRef)
	if err != nil {
		return "", fmt.Errorf("resolve runtime release source %s: %w", sourceRef, err)
	}

	if !strings.HasPrefix(digest, "sha256:") || !domaincontainer.ValidSHA256Hex(strings.TrimPrefix(digest, "sha256:")) {
		return "", fmt.Errorf("runtime release source %s returned invalid digest %q: %w", sourceRef, digest, errs.ErrValidation)
	}

	pinnedRef := repo + "@" + digest

	children, err := runtimeReleaseChildren(ctx, registry, repo, digest, img.Archs)
	if err != nil {
		return "", err
	}

	if !in.SkipVerify {
		if err := verifyRuntimeReleaseEvidence(ctx, verifier, out, in, pinnedRef, children); err != nil {
			return "", err
		}
	}

	return pinnedRef, nil
}

func promoteRuntimeReleaseTags(ctx context.Context, registry runtimePromotionRegistry, pinnedRef, releaseTag string) error {
	repo, digest, _ := strings.Cut(pinnedRef, "@")
	meta := SignerImageMetadata{Ref: pinnedRef, Digest: digest}

	// Recheck the exact version at write time. Only aliases can move.
	ready, err := imageledger.CheckImmutableTag(ctx, registry, repo+":"+releaseTag, digest)
	if err != nil {
		return err
	}

	for _, tag := range runtimeReleaseDestTags(releaseTag) {
		dest := repo + ":" + tag
		if tag != releaseTag || !ready {
			if err := promoteRuntimeTag(ctx, registry, meta, dest); err != nil {
				return err
			}
		}

		if err := verifyRuntimePromotedBytes(ctx, registry, dest, digest); err != nil {
			return err
		}
	}

	return nil
}

// Skipping Cosign never relaxes the build's native platform contract.
func runtimeReleaseChildren(ctx context.Context, registry RawManifestRegistry, repo, digest string, archs []string) ([]string, error) {
	pinnedRef := repo + "@" + digest

	raw, err := registry.Manifest(ctx, pinnedRef)
	if err != nil {
		return nil, fmt.Errorf("fetch runtime index manifest %s: %w", pinnedRef, err)
	}

	if got, err := digestRawManifest(raw, pinnedRef); err != nil || got != digest {
		return nil, fmt.Errorf("runtime index manifest bytes do not match resolved digest %s: %w", digest, errs.ErrValidation)
	}

	refs, err := runtimeIndexPartition(raw, repo)
	if err != nil {
		return nil, fmt.Errorf("invalid native runtime index %s: %w", pinnedRef, errs.ErrValidation)
	}

	if len(refs) != len(archs) {
		return nil, fmt.Errorf("runtime index %s must contain exactly %v: %w", pinnedRef, archs, errs.ErrValidation)
	}

	children := make([]string, 0, len(archs))
	for _, arch := range archs {
		if refs[arch] == "" {
			return nil, fmt.Errorf("runtime index %s missing %s: %w", pinnedRef, arch, errs.ErrValidation)
		}

		children = append(children, refs[arch])
	}

	return children, nil
}

func verifyRuntimeReleaseEvidence(ctx context.Context, verifier imageEvidenceVerifier, out io.Writer, in RuntimeReleasePromoteInput, pinnedRef string, children []string) error {
	promoteIn := RuntimePublicationPromoteInput{
		PublicKey:                    in.PublicKey,
		Keyless:                      in.Keyless,
		CertIdentityRegexp:           in.CertIdentityRegexp,
		CertOIDCIssuer:               in.CertOIDCIssuer,
		CertGitHubWorkflowRepository: in.CertGitHubWorkflowRepository,
	}

	if err := verifier.VerifyImage(ctx, runtimeImageVerifyRequest(promoteIn, pinnedRef), out); err != nil {
		return fmt.Errorf("verify runtime image signature %s: %w", pinnedRef, err)
	}

	var verified bytes.Buffer
	if err := verifier.VerifyAttestationOutput(ctx, runtimeAttestationVerifyRequest(promoteIn, pinnedRef, domaincontainer.PredicateTypeSLSAProvenance1), &verified, out); err != nil {
		return fmt.Errorf("verify runtime SLSA provenance %s: %w", pinnedRef, err)
	}

	if err := requireRuntimeSourceCommit(verified.Bytes(), in.SourceSHA); err != nil {
		return fmt.Errorf("check runtime SLSA provenance %s: %w", pinnedRef, err)
	}

	for _, childRef := range children {
		if err := verifier.VerifyImage(ctx, runtimeImageVerifyRequest(promoteIn, childRef), out); err != nil {
			return fmt.Errorf("verify runtime child signature %s: %w", childRef, err)
		}

		if err := verifier.VerifyAttestation(ctx, runtimeAttestationVerifyRequest(promoteIn, childRef, domaincontainer.PredicateTypeCycloneDX), out); err != nil {
			return fmt.Errorf("verify runtime child SBOM attestation %s: %w", childRef, err)
		}
	}

	return nil
}

// Cosign binds the subject to the pinned digest. Bind the full commit to the
// signed source/ref pair, not to an arbitrary dependency or the SHA tag.
func requireRuntimeSourceCommit(body []byte, sha string) error {
	envelopes, err := provenance.Envelopes(body)
	if err != nil {
		return err
	}

	for _, envelope := range envelopes {
		payload, ok := provenance.EnvelopePayload(envelope)
		if !ok {
			continue
		}

		statement, err := provenance.DecodeStatement(payload)
		if err != nil {
			return err
		}

		if provenance.StatementString(statement, "predicateType") != provenance.PredicateTypeV1 {
			continue
		}

		build, _ := provenance.NestedMap(statement, "predicate", "buildDefinition")
		params, _ := provenance.NestedMap(build, "externalParameters")
		source, ok := strings.CutPrefix(provenance.StatementString(params, "source"), "git+")

		ref := provenance.StatementString(params, "ref")
		if ok && source != "" && ref != "" && releaseImageHasSourceDependency(build, releaseImageProvenanceExpectation{
			Source: source, Tag: ref, Commit: sha,
		}) {
			return nil
		}
	}

	return fmt.Errorf("signed runtime provenance lacks the expected source commit %s: %w", sha, errs.ErrValidation)
}
