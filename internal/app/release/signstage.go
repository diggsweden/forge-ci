// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/diggsweden/forge-ci/internal/cliio"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// SignStageDeps holds the trust-boundary signers used by SignStage. Each signer
// is constructed by the caller with isolated subprocess credentials so no shell
// unset blacklist is needed between steps.
type SignStageDeps struct {
	GPGPackageSigner gpgPackageSigner
	FileSigner       Signer
	EvidenceSigner   Signer
}

// SignStageInput drives SignStage — the complete post-import signing stage for
// a release dist directory:
//  1. Optional GPG distro-package signing (.deb/.rpm)
//  2. Unsigned SLSA provenance generation over the validated checksums
//  3. Release file + provenance signing (GPG or Cosign)
//  4. Optional evidence-section signing (Cosign)
//  5. Final release file manifest write (refuses any unsigned file)
type SignStageInput struct {
	ReleaseFiles       FilesInput
	Provenance         ProvenanceInput
	ProvenanceOutput   string // defaults to <dist-dir>/slsa-provenance.intoto.json
	SignDistroPackages bool
	GPGPrivateKey      string
	GPGPassphrase      string
	GPGFingerprint     string
	SignEvidence       bool
}

// SignStage executes the complete release signing stage in-process.
func SignStage(ctx context.Context, deps SignStageDeps, out io.Writer, in SignStageInput) (*FileManifest, error) {
	if deps.FileSigner == nil {
		return nil, fmt.Errorf("sign-stage: file signer is required: %w", errs.ErrUsage)
	}

	if in.SignDistroPackages {
		if deps.GPGPackageSigner == nil {
			return nil, fmt.Errorf("sign-stage: GPG package signer is required when sign-distro-packages is true: %w", errs.ErrUsage)
		}

		if _, err := GPGSignPackages(ctx, deps.GPGPackageSigner, out, GPGSignPackagesInput{
			PrivateKey:  in.GPGPrivateKey,
			Fingerprint: in.GPGFingerprint,
			Passphrase:  in.GPGPassphrase,
			Dir:         in.ReleaseFiles.DistDir,
		}); err != nil {
			return nil, err
		}
	}

	provenanceOutput := in.ProvenanceOutput
	if provenanceOutput == "" {
		distDir := in.ReleaseFiles.DistDir
		if distDir == "" {
			distDir = "dist"
		}

		provenanceOutput = filepath.Join(distDir, "slsa-provenance.intoto.json")
	}

	checksums, err := ReadValidatedReleaseChecksums(in.ReleaseFiles, "")
	if err != nil {
		return nil, err
	}

	provIn := in.Provenance
	provIn.Checksums = bytes.NewReader(checksums)

	statement, err := GenerateProvenance(provIn)
	if err != nil {
		return nil, err
	}

	if err := cliio.WriteFile(provenanceOutput, statement, 0o644); err != nil {
		return nil, err
	}

	if err := SignArtifacts(ctx, deps.FileSigner, out, SignInput{
		ReleaseFiles:          in.ReleaseFiles,
		ChecksumsFromManifest: true,
		FilesFromManifest:     true,
		Files:                 []string{provenanceOutput},
	}); err != nil {
		return nil, err
	}

	if in.SignEvidence {
		if deps.EvidenceSigner == nil {
			return nil, fmt.Errorf("sign-stage: evidence signer is required when sign-evidence is true: %w", errs.ErrUsage)
		}

		if err := SignArtifacts(ctx, deps.EvidenceSigner, out, SignInput{
			ReleaseFiles:      in.ReleaseFiles,
			SkipChecksumsFile: true,
			ManifestSections:  []string{"evidence"},
		}); err != nil {
			return nil, err
		}
	}

	return WriteReleaseFileManifest(WriteReleaseFileManifestInput{
		FilesInput: in.ReleaseFiles,
	})
}
