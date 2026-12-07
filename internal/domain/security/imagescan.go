// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package security

import (
	"context"
	"io"
)

// ImageScanRequest selects a registry image or a local OCI layout. The
// scanner writes its report to ReportPath; the caller owns its publication.
type ImageScanRequest struct {
	ImageRef, OCILayout, Platform      string
	ReportPath, Severities, IgnoreFile string
	RequireDatabaseEvidence            bool
}

// ImageScanner executes a scan without deciding whether findings block.
// The existing report consumer still expects Trivy JSON; replace that
// format dependency when introducing a second scanner.
type ImageScanner interface {
	ScanImage(ctx context.Context, out, stderr io.Writer, request ImageScanRequest) (TrivyDatabases, error)
}
