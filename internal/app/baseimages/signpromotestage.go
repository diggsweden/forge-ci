// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package baseimages

import (
	"context"
	"fmt"
	"io"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// PromoteAndVerifyInput drives PromoteAndVerifyBaseImages — a single stage verb
// that promotes verified candidate base images to their immutable tags and
// immediately authenticates the promoted set as trusted parents for child builds.
type PromoteAndVerifyInput struct {
	Promote BaseImagePromoteInput
	Verify  BaseImageVerifyExistingInput
}

// PromoteAndVerifyResult combines the promotion outputs with the authenticated
// parent projection returned by VerifyExistingBaseImages.
type PromoteAndVerifyResult struct {
	Promoted BaseImagePromoteResult
	Verified BaseImageVerifyExistingResult
}

// PromoteAndVerifyBaseImages promotes candidate base images and verifies every
// requested flavor in-process, refusing any partial promotion or missing parent.
func PromoteAndVerifyBaseImages(
	ctx context.Context,
	registry baseImageRegistry,
	verifier imageEvidenceVerifier,
	out io.Writer,
	in PromoteAndVerifyInput,
) (PromoteAndVerifyResult, error) {
	promoted, err := PromoteBaseImages(ctx, registry, verifier, out, in.Promote)
	if err != nil {
		return PromoteAndVerifyResult{}, err
	}

	verifyIn := in.Verify
	verifyIn.Authenticated = true

	verified, err := VerifyExistingBaseImages(ctx, registry, verifier, out, verifyIn)
	if err != nil {
		return PromoteAndVerifyResult{}, err
	}

	if verified.MissingFlavorsJSON != "" && verified.MissingFlavorsJSON != "[]" {
		return PromoteAndVerifyResult{}, fmt.Errorf("base images promote-and-verify: flavors still missing after promotion: %s: %w", verified.MissingFlavorsJSON, errs.ErrValidation)
	}

	return PromoteAndVerifyResult{
		Promoted: promoted,
		Verified: verified,
	}, nil
}
