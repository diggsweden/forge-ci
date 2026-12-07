// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package version

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/diggsweden/forge-ci/internal/clicolor"
	"github.com/diggsweden/forge-ci/internal/domain/ci"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/git"
	"github.com/diggsweden/forge-ci/internal/domain/version"
)

// releaseContextOps is the slice of adapter/git.Repo this use case needs.
type releaseContextOps interface {
	TaggerInfo(ctx context.Context, tag string) (git.TaggerInfo, error)
}

// ReleaseContextInput drives `forge-ci version derive-release`.
type ReleaseContextInput struct {
	Ref                   string // the pushed ref, e.g. "release-request/v3.5.7"
	RequireReleaseRequest bool   // reject refs outside release-request/
	ReleasePolicy         string
	TrailerMode           string // default or coauthor-only
}

// ReleaseContext derives the release identity from the pushed request ref
// and emits it as CI outputs, so workflows never hand-roll prefix-stripping
// or tagger extraction in bash. From `release-request/v3.5.7` it emits:
//
//	release-tag      = v3.5.7
//	version          = 3.5.7
//	release-request  = release-request/v3.5.7
//	commit-trailers  = (multi-line) git trailers recording the original tagger
//
// A non-request ref is treated as the release tag verbatim (release-request
// is then empty and no request trailer is added) so the command degrades
// cleanly. The commit-trailers block records WHO authorised the release —
// the original (human) tagger of the immutable, signed request tag — for the
// bot's release commit; the request tag itself remains the cryptographic
// anchor.
func ReleaseContext(ctx context.Context, repo releaseContextOps, in ReleaseContextInput, sink ci.OutputSink, manifest ci.ManifestSink, out io.Writer) error {
	ref := in.Ref
	if ref == "" {
		return fmt.Errorf("release-context: ref is required: %w", errs.ErrUsage)
	}

	if strings.ContainsAny(ref, "\r\n") {
		return fmt.Errorf("release-context: ref must be a single-line value: %w", errs.ErrValidation)
	}

	trailerMode, err := normalizeTrailerMode(in.TrailerMode)
	if err != nil {
		return err
	}

	releaseTag, requestRef, err := deriveReleaseIdentity(in)
	if err != nil {
		return err
	}

	releaseVersion := version.StripVPrefix(releaseTag)

	trailers := buildReleaseTrailers(ctx, repo, requestRef, trailerMode)

	if err := emitReleaseContextOutputs(ctx, sink, manifest, releaseTag, releaseVersion, requestRef, trailers); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "%s Release tag %s (version %s)\n", clicolor.Check(out), releaseTag, releaseVersion)

	return nil
}

// trailerModeDefault and trailerModeCoauthorOnly are the accepted
// ReleaseContextInput.TrailerMode values, named after the trailer shape they
// emit rather than any consumer: "default" adds Release-Authorized-By +
// Co-authored-by; "coauthor-only" emits Co-authored-by alone.
const (
	trailerModeDefault      = "default"
	trailerModeCoauthorOnly = "coauthor-only"
)

// normalizeTrailerMode applies the default trailer mode and rejects unknown
// modes.
func normalizeTrailerMode(mode string) (string, error) {
	switch mode {
	case "":
		return trailerModeDefault, nil
	case trailerModeDefault, trailerModeCoauthorOnly:
		return mode, nil
	default:
		return "", fmt.Errorf("release-context: trailer mode must be %q or %q (got %q): %w",
			trailerModeDefault, trailerModeCoauthorOnly, mode, errs.ErrUsage)
	}
}

// deriveReleaseIdentity resolves the release tag and (optional) request ref
// from the pushed ref, enforcing request identity and the release policy.
func deriveReleaseIdentity(in ReleaseContextInput) (string, string, error) {
	releaseTag := in.Ref
	requestRef := ""

	if final, ok := version.ReleaseRequestVersion(in.Ref); ok {
		releaseTag = final
		requestRef = strings.TrimPrefix(in.Ref, "refs/tags/")
	} else if in.RequireReleaseRequest {
		return "", "", fmt.Errorf("release-context: ref must be %svMAJOR.MINOR.PATCH (got %q): %w", version.ReleaseRequestPrefix, in.Ref, errs.ErrValidation)
	}

	if _, err := version.ValidateReleaseTag(releaseTag, in.ReleasePolicy); err != nil {
		return "", "", fmt.Errorf("release-context: %w", err)
	}

	return releaseTag, requestRef, nil
}

// emitReleaseContextOutputs writes the derived identity as CI outputs; a
// nil sink (no CI output file) is a no-op.
func emitReleaseContextOutputs(ctx context.Context, sink ci.OutputSink, manifest ci.ManifestSink, releaseTag, releaseVersion, requestRef string, trailers []string) error {
	if sink == nil {
		return nil
	}

	// Fixed order (not a map range) so the output keys are emitted
	// deterministically — matching the rest of the codebase's byte-stable
	// output discipline.
	outputs := []struct{ key, value string }{
		{"release-tag", releaseTag},
		{"version", releaseVersion},
		{"release-request", requestRef},
	}
	for _, o := range outputs {
		if err := sink.Set(ctx, o.key, o.value); err != nil {
			return fmt.Errorf("emit %s: %w", o.key, err)
		}
	}

	if err := ci.EmitMultiline(ctx, sink, manifest, "release-context",
		ci.MultilineEntry{Key: "commit-trailers", Lines: trailers}); err != nil {
		return fmt.Errorf("emit commit-trailers: %w", err)
	}

	return nil
}

// buildReleaseTrailers assembles the git trailers that record the original
// tagger in the bot's release commit. For a request-driven release it adds a
// Release-Request pointer plus the tagger identity (Release-Authorized-By +
// Co-authored-by) read from the signed request tag. Best-effort: a missing
// or unreadable tagger just yields fewer trailers, never an error.
func buildReleaseTrailers(ctx context.Context, repo releaseContextOps, requestRef, mode string) []string {
	if requestRef == "" {
		return nil
	}

	trailers := []string{"Release-Request: " + requestRef}

	// An identity without both a name and an address names nobody, in
	// either mode: "Co-authored-by: Ada <>" is not attribution.
	info, err := repo.TaggerInfo(ctx, requestRef)
	if err != nil || !completeTaggerIdentity(info.Tagger) {
		return trailers
	}

	if mode == trailerModeCoauthorOnly {
		return append(trailers, "Co-authored-by: "+info.Tagger)
	}

	return append(trailers,
		"Release-Authorized-By: "+info.Tagger,
		"Co-authored-by: "+info.Tagger,
	)
}

func completeTaggerIdentity(identity string) bool {
	name, rest, ok := strings.Cut(identity, " <")
	if !ok || strings.TrimSpace(name) == "" {
		return false
	}

	email := strings.TrimSuffix(rest, ">")

	return strings.TrimSpace(email) != ""
}
