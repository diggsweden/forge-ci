// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package sbom

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/diggsweden/forge-ci/internal/clicolor"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/pathsafe"
)

// FileSigner signs one SBOM file, emitting a detached signature sidecar
// (cosign produces <file>.bundle). Satisfied by app/release.CosignSigner, so
// `sbom assemble --sign` reuses the same signing path as `release sign` — this
// package stays free of cosign/adapter imports.
type FileSigner interface {
	SignFile(ctx context.Context, file string) error
}

// SignAssembled signs only the files produced by this invocation.
func SignAssembled(ctx context.Context, signer FileSigner, files []string, out io.Writer) error {
	files = slices.Clone(files)
	slices.Sort(files)

	for _, file := range files {
		if err := validateSigningFile(file); err != nil {
			return err
		}
	}

	if len(files) == 0 {
		_, _ = fmt.Fprintln(out, "🔏 Signing: no assembled SBOMs found, nothing to sign")

		return nil
	}

	_, _ = fmt.Fprintln(out, "🔏 Signing assembled SBOMs...")

	for _, file := range files {
		if signErr := signer.SignFile(ctx, file); signErr != nil {
			return fmt.Errorf("sign %s: %w", file, signErr)
		}

		_, _ = fmt.Fprintf(out, "   %s %s.sigstore.json\n", clicolor.Check(out), file)
	}

	return nil
}

func validateSigningFile(file string) error {
	root, err := pathsafe.OpenRoot(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	info, err := root.Lstat(filepath.Base(file))
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("SBOM %s must be a regular file: %w", file, errs.ErrValidation)
	}

	return nil
}
