// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package consumer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/git"
)

// ForkTemplatePaths lists the upstream Forgejo example files `setup fork`
// renders into a Forgejo softfork's `.forgejo/workflows/` directory.
const (
	ForkTemplateSignerImage   = "examples/forgejo/signer-image.yml"
	ForkTemplateSelfRelease   = "examples/forgejo/self-release.yml"
	ForkTemplateSelfRuntime   = "examples/forgejo/self-runtime-images.yml"
	ForkTemplateKanikoJob     = "examples/forgejo/kaniko-job-image.yml"
	forkWorkflowSignerImage   = ".forgejo/workflows/self-signer-image.yml"
	forkWorkflowSelfRelease   = ".forgejo/workflows/self-release.yml"
	forkWorkflowSelfRuntime   = ".forgejo/workflows/self-runtime-images.yml"
	forkWorkflowKanikoJob     = ".forgejo/workflows/self-kaniko-job-image.yml"
	forkForgeForgejo          = "forgejo"
	forkForgeGitLab           = "gitlab"
	placeholderSignerDigest   = "PIN_SIGNER_IMAGE_DIGEST"
	placeholderImageDigest    = "PIN_IMAGE_DIGEST"
	placeholderCosignKeySHA   = "PIN_COSIGN_PUBLIC_KEY_SHA256"
	placeholderSignerImageRef = "FORGE_HOST/OWNER/forge-ci-signer@sha256:PIN_SIGNER_IMAGE_DIGEST"
)

var (
	forkHostRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)
	forkOwnerRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
	forkWordRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	forkRepoRe   = regexp.MustCompile(`^[^\s'@]+$`)
	forkDigestRe = regexp.MustCompile(`^[^\s'@]+@sha256:[0-9a-f]{64}$`)
)

// ForkInput describes one `forge-ci setup fork` invocation.
type ForkInput struct {
	Forge                 string // forgejo | gitlab
	Host                  string // e.g. codefloe.com or gitlab.example.org
	Owner                 string // organization or group path, e.g. itiquette
	Commit                string // full 40- or 64-hex commit SHA to pin
	PolicyWord            string // fork:<word> tag namespace (default: lowercased last segment of Owner)
	SignerImageRepository string // e.g. ghcr.io/itiquette/forge-ci-signer (optional; defaults to <host>/<owner>/forge-ci-signer)
	KanikoImageRepository string // optional; when set on Forgejo, also renders self-kaniko-job-image.yml
	SignerImage           string // optional digest-pinned signer image once built
	CheckImage            string // optional digest-pinned GitLab check job image (@sha256:...)
	CosignPublicKeySHA256 string // optional 64-hex SHA-256 of the fork's cosign public key
}

// ForkFile is one rendered overlay file to write into the fork checkout.
type ForkFile struct {
	Path    string
	Content string
}

// Validate checks every ForkInput field and returns a normalized copy.
func (in ForkInput) Validate() (ForkInput, error) {
	norm := in
	norm.Forge = strings.ToLower(strings.TrimSpace(in.Forge))
	norm.Host = strings.TrimSpace(in.Host)
	norm.Owner = strings.Trim(strings.TrimSpace(in.Owner), "/")
	norm.Commit = strings.ToLower(strings.TrimSpace(in.Commit))
	norm.PolicyWord = strings.ToLower(strings.TrimSpace(in.PolicyWord))
	norm.SignerImageRepository = strings.TrimSpace(in.SignerImageRepository)
	norm.KanikoImageRepository = strings.TrimSpace(in.KanikoImageRepository)
	norm.SignerImage = strings.TrimSpace(in.SignerImage)
	norm.CheckImage = strings.TrimSpace(in.CheckImage)
	norm.CosignPublicKeySHA256 = strings.ToLower(strings.TrimSpace(in.CosignPublicKeySHA256))

	if norm.Forge != forkForgeForgejo && norm.Forge != forkForgeGitLab {
		return ForkInput{}, fmt.Errorf("setup fork: --forge must be forgejo or gitlab (got %q; GitHub forks need no overlay): %w", in.Forge, errs.ErrUsage)
	}

	if err := validateForkCoordinates(norm); err != nil {
		return ForkInput{}, err
	}

	if norm.PolicyWord == "" {
		norm.PolicyWord = defaultPolicyWord(norm.Owner)
	}

	if !forkWordRe.MatchString(norm.PolicyWord) {
		return ForkInput{}, fmt.Errorf("setup fork: --policy-word %q must match [a-z][a-z0-9-]{0,31}: %w", norm.PolicyWord, errs.ErrUsage)
	}

	if err := validateForkOptionalPins(norm); err != nil {
		return ForkInput{}, err
	}

	return norm, nil
}

func validateForkCoordinates(in ForkInput) error {
	if !forkHostRe.MatchString(in.Host) {
		return fmt.Errorf("setup fork: --host must be a bare hostname without scheme or path (got %q): %w", in.Host, errs.ErrUsage)
	}

	if !forkOwnerRe.MatchString(in.Owner) {
		return fmt.Errorf("setup fork: --owner %q is not a valid organization or group path: %w", in.Owner, errs.ErrUsage)
	}

	if in.Forge == forkForgeForgejo && !git.ValidCommitSHA(in.Commit) {
		return fmt.Errorf("setup fork: --commit must be a 40- or 64-hex commit SHA (got %q): %w", in.Commit, errs.ErrUsage)
	}

	return nil
}

func validateForkOptionalPins(in ForkInput) error {
	if in.SignerImageRepository != "" && !forkRepoRe.MatchString(in.SignerImageRepository) {
		return fmt.Errorf("setup fork: --signer-image-repo %q must be an OCI repository without tag or digest: %w", in.SignerImageRepository, errs.ErrUsage)
	}

	if in.KanikoImageRepository != "" && !forkRepoRe.MatchString(in.KanikoImageRepository) {
		return fmt.Errorf("setup fork: --kaniko-image-repo %q must be an OCI repository without tag or digest: %w", in.KanikoImageRepository, errs.ErrUsage)
	}

	if in.SignerImage != "" && !forkDigestRe.MatchString(in.SignerImage) {
		return fmt.Errorf("setup fork: --signer-image %q must be pinned by @sha256:<64 hex>: %w", in.SignerImage, errs.ErrUsage)
	}

	if in.CheckImage != "" && !forkDigestRe.MatchString(in.CheckImage) {
		return fmt.Errorf("setup fork: --check-image %q must be pinned by @sha256:<64 hex>: %w", in.CheckImage, errs.ErrUsage)
	}

	if in.CosignPublicKeySHA256 != "" && !container.ValidSHA256Hex(in.CosignPublicKeySHA256) {
		return fmt.Errorf("setup fork: --cosign-public-key-sha256 must be 64 lowercase hex characters: %w", errs.ErrUsage)
	}

	return nil
}

func defaultPolicyWord(owner string) string {
	seg := owner
	if _, after, ok := strings.CutLast(owner, "/"); ok {
		seg = after
	}

	return strings.ToLower(seg)
}

// RenderForkFiles renders the overlay files and ordered human bootstrap steps
// for a Forgejo or GitLab fork of forge-ci. For Forgejo, templates must supply
// the contents of the upstream examples/forgejo/*.yml files.
func RenderForkFiles(raw ForkInput, templates map[string]string) ([]ForkFile, []string, error) {
	in, err := raw.Validate()
	if err != nil {
		return nil, nil, err
	}

	defaultsFile := ForkFile{Path: DefaultsFile, Content: renderConsumerDefaults(in)}
	if in.Forge == forkForgeGitLab {
		return []ForkFile{defaultsFile}, gitLabForkSteps(in), nil
	}

	forgejoFiles, err := renderForgejoForkWorkflows(in, templates)
	if err != nil {
		return nil, nil, err
	}

	files := make([]ForkFile, 0, 1+len(forgejoFiles))
	files = append(files, defaultsFile)
	files = append(files, forgejoFiles...)

	return files, forgejoForkSteps(in), nil
}

func renderConsumerDefaults(in ForkInput) string {
	if in.Forge == forkForgeGitLab {
		return renderGitLabConsumerDefaults(in)
	}

	signerRepo := in.SignerImageRepository
	if signerRepo == "" {
		signerRepo = in.Host + "/" + in.Owner + "/forge-ci-signer"
	}

	signerImage := in.SignerImage
	if signerImage == "" {
		signerImage = signerRepo + "@sha256:" + placeholderSignerDigest
	}

	cosignSHA := in.CosignPublicKeySHA256
	if cosignSHA == "" {
		cosignSHA = placeholderCosignKeySHA
	}

	return fmt.Sprintf(`# SPDX-FileCopyrightText: 2026 %s contributors
# SPDX-License-Identifier: CC0-1.0
#
# Values forge-ci init and forge-ci pin apply to consumers of this fork.
forge: %s
signer-image: %s
cosign-public-key-sha256: %s
`, in.Owner, in.Forge, signerImage, cosignSHA)
}

func renderGitLabConsumerDefaults(in ForkInput) string {
	checkImage := in.CheckImage
	if checkImage == "" {
		checkImage = in.Host + "/" + in.Owner + "/check-tools@sha256:" + placeholderImageDigest
	}

	var buf strings.Builder

	fmt.Fprintf(&buf, `# SPDX-FileCopyrightText: 2026 %s contributors
# SPDX-License-Identifier: CC0-1.0
#
# Values forge-ci init and forge-ci pin apply to consumers of this fork.
# Optional maps: nanolinter-images (<flavour>: <ref>@sha256:<digest>) and
# runtime-images (<family>: <ref>@sha256:<digest>).
forge: gitlab
check-image: %s
`, in.Owner, checkImage)

	if in.SignerImage != "" {
		fmt.Fprintf(&buf, "signer-image: %s\n", in.SignerImage)
	}

	if in.CosignPublicKeySHA256 != "" {
		fmt.Fprintf(&buf, "cosign-public-key-sha256: %s\n", in.CosignPublicKeySHA256)
	}

	return buf.String()
}

func renderForgejoForkWorkflows(in ForkInput, templates map[string]string) ([]ForkFile, error) {
	required := []string{ForkTemplateSignerImage, ForkTemplateSelfRelease, ForkTemplateSelfRuntime}
	if in.KanikoImageRepository != "" {
		required = append(required, ForkTemplateKanikoJob)
	}

	for _, key := range required {
		if templates[key] == "" {
			return nil, fmt.Errorf("setup fork: missing upstream template %s: %w", key, errs.ErrMissingInput)
		}
	}

	signer := renderSignerTemplate(templates[ForkTemplateSignerImage], in)
	release := renderSelfReleaseTemplate(templates[ForkTemplateSelfRelease], in)
	runtime := renderSignerAndKeyPins(templates[ForkTemplateSelfRuntime], in)

	files := []ForkFile{
		{Path: forkWorkflowSignerImage, Content: signer},
		{Path: forkWorkflowSelfRelease, Content: release},
		{Path: forkWorkflowSelfRuntime, Content: runtime},
	}

	if in.KanikoImageRepository != "" {
		kaniko := replaceCommonForkPlaceholders(templates[ForkTemplateKanikoJob], in)
		kaniko = strings.ReplaceAll(kaniko, "KANIKO_JOB_IMAGE: KANIKO_JOB_IMAGE", "KANIKO_JOB_IMAGE: "+in.KanikoImageRepository)
		files = append(files, ForkFile{Path: forkWorkflowKanikoJob, Content: kaniko})
	}

	return files, nil
}

func renderSignerTemplate(body string, in ForkInput) string {
	out := replaceCommonForkPlaceholders(body, in)
	out = strings.ReplaceAll(out, ".forgejo/workflows/signer-image.yml", forkWorkflowSignerImage)

	signerRepo := in.SignerImageRepository
	if signerRepo == "" && in.SignerImage != "" {
		signerRepo, _, _ = strings.Cut(in.SignerImage, "@")
	}

	if signerRepo != "" {
		out = strings.ReplaceAll(out, `SIGNER_IMAGE_REPOSITORY: ""`, "SIGNER_IMAGE_REPOSITORY: "+signerRepo)
	}

	return out
}

func renderSelfReleaseTemplate(body string, in ForkInput) string {
	out := renderSignerAndKeyPins(body, in)
	out = strings.ReplaceAll(out, "release-policy: fork:FIXME", "release-policy: fork:"+in.PolicyWord)

	return out
}

func renderSignerAndKeyPins(body string, in ForkInput) string {
	out := body
	if in.SignerImage != "" {
		out = strings.ReplaceAll(out, placeholderSignerImageRef, in.SignerImage)
	} else if in.SignerImageRepository != "" {
		out = strings.ReplaceAll(out, placeholderSignerImageRef, in.SignerImageRepository+"@sha256:"+placeholderSignerDigest)
	}

	if in.CosignPublicKeySHA256 != "" {
		out = strings.ReplaceAll(out, placeholderCosignKeySHA, in.CosignPublicKeySHA256)
	}

	return replaceCommonForkPlaceholders(out, in)
}

func replaceCommonForkPlaceholders(body string, in ForkInput) string {
	replacer := strings.NewReplacer(
		"FORGE_HOST", in.Host,
		"OWNER", in.Owner,
		"PIN_FORGE_CI_SHA", in.Commit,
	)

	return replacer.Replace(body)
}

func forgejoForkSteps(in ForkInput) []string {
	steps := []string{
		"1. Configure repo variables (CI_RUNNER_LABEL, CI_RUNNER_LABEL_ARM64, SIGNER_REGISTRY_USER) and separate secrets (ENGINE_PACKAGE_TOKEN, SIGNER_REGISTRY_TOKEN).",
		"2. Commit the overlay on main and dispatch self-signer-image.yml to publish forge-ci-linux-{amd64,arm64} and build your signer image.",
		"3. Copy the printed signer-image digest into .forge-ci/consumer-defaults.yml and .forgejo/workflows/self-release.yml (and fill cosign-public-key-sha256).",
		"4. Add your release signers with `forge-ci setup signer --principal you@example.org --public-key ~/.ssh/id_ed25519.pub`.",
	}
	if in.KanikoImageRepository != "" {
		steps = append(steps, "5. Dispatch self-kaniko-job-image.yml and record its printed index digest in the CI_IMAGE_BUILDER_JOB_IMAGE variable.")
		steps = append(steps, fmt.Sprintf("6. Push a signed release-request/vX.Y.Z-%s.1 tag at main, then onboard consumers with `forge-ci init <fork-checkout>`.", in.PolicyWord))

		return steps
	}

	steps = append(steps, fmt.Sprintf("5. Push a signed release-request/vX.Y.Z-%s.1 tag at main, then onboard consumers with `forge-ci init <fork-checkout>`.", in.PolicyWord))

	return steps
}

func gitLabForkSteps(in ForkInput) []string {
	return []string{
		fmt.Sprintf("1. Push this fork to https://%s/%s/forge-ci, mark it as a CI/CD Catalog project if using Catalog components, and publish forge-ci-linux-{amd64,arm64} to its Generic Package Registry.", in.Host, in.Owner),
		"2. Build and digest-pin your check-image (and optional nanolinter-images / runtime-images) in .forge-ci/consumer-defaults.yml.",
		"3. Commit .forge-ci/consumer-defaults.yml and tag your fork release; consumers can then run `forge-ci init <fork-checkout>` and `forge-ci pin <fork-checkout>`.",
	}
}
