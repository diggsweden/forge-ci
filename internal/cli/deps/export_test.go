// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package deps

import (
	"context"
	"io"
	"os"

	"github.com/diggsweden/forge-ci/internal/domain/output"
)

// Build wires Deps for the detected platform, as FromCmd does, for tests.
func Build(ctx context.Context) (*Deps, error) {
	return buildWithSummaryLog(ctx, nil, os.Stdout)
}

// WithFormat builds Deps in format, runs fn and closes the sinks, for tests.
func WithFormat(ctx context.Context, format output.Format, stdout io.Writer, fn func(*Deps) error) error {
	return withFormat(ctx, nil, format, stdout, os.Stderr, fn)
}
