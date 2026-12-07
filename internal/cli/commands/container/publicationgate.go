// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/diggsweden/forge-ci/internal/domain/security"

	appsecurity "github.com/diggsweden/forge-ci/internal/app/security"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/domain/output"
)

// thresholdGate scans each native layout at the plan's blocking threshold.
// The administrator's enforcement policy still decides whether findings block.
func thresholdGate(scanner security.ImageScanner, annot output.Annotator) func(context.Context, string, string, string) error {
	return func(ctx context.Context, layout, platform, severity string) error {
		tempRoot, err := cienv.TempRoot("")
		if err != nil {
			return err
		}

		reports, err := os.MkdirTemp(tempRoot, "forge-ci-image-gate-")
		if err != nil {
			return fmt.Errorf("create image gate report directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(reports) }()

		return appsecurity.ScanContainer(ctx, scanner, os.Stderr, os.Stderr, annot, appsecurity.ScanContainerInput{
			TempRoot: tempRoot,
			ImageRef: "image layout (" + platform + ")", OCILayout: layout, Platform: platform,
			JSONFile: filepath.Join(reports, "trivy.json"), SARIFFile: filepath.Join(reports, "trivy.sarif"),
			GitLabReportFile: filepath.Join(reports, "gitlab.json"), Severity: severity,
			SourceDateEpoch: cienv.SourceDateEpoch(),
		})
	}
}
