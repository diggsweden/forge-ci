// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package trivy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/security"
	"github.com/diggsweden/forge-ci/internal/retry"
)

const imageCommand = "image"

// ScanImage runs the requested scan using the configured database sources.
func (a *Adapter) ScanImage(ctx context.Context, out, stderr io.Writer, req security.ImageScanRequest) (security.TrivyDatabases, error) {
	return ImageRunner(a.RunInherit).ScanImage(ctx, out, stderr, req)
}

// ImageRunner separates command translation from process execution, so
// callers' protocol tests can exercise the real scanner argument mapping.
type ImageRunner func(context.Context, io.Writer, io.Writer, ...string) (int, error)

// ScanImage translates the request and collects database evidence when requested.
func (run ImageRunner) ScanImage(ctx context.Context, out, stderr io.Writer, req security.ImageScanRequest) (security.TrivyDatabases, error) {
	var result security.TrivyDatabases

	for _, path := range []*string{&req.ReportPath, &req.IgnoreFile, &req.OCILayout} {
		if *path != "" {
			absolute, err := filepath.Abs(*path)
			if err != nil {
				return result, fmt.Errorf("resolve %s: %w", *path, err)
			}

			*path = absolute
		}
	}

	args := imageScanArgs(req)

	if err := run.command(ctx, out, stderr, args...); err != nil {
		return result, err
	}

	if !req.RequireDatabaseEvidence {
		return result, nil
	}

	var body bytes.Buffer
	if err := run.command(ctx, &body, stderr, "version", "--format", "json"); err != nil {
		return result, err
	}

	return security.ParseTrivyDatabases(body.Bytes())
}

func imageScanArgs(req security.ImageScanRequest) []string {
	args := []string{imageCommand}
	if req.Severities == "" {
		args = append(args, "--input", req.OCILayout, "--scanners", "vuln", "--skip-version-check", "--no-progress", "--timeout", "30m", "--format", "json", "--output", req.ReportPath)

		return args
	}

	args = append(args, "--format", "json", "--output", req.ReportPath, "--severity", req.Severities, "--pkg-types", "os,library", "--scanners", "vuln", "--skip-version-check", "--no-progress", "--timeout", "30m", "--exit-code", "0")
	if req.IgnoreFile != "" {
		args = append(args, "--ignorefile", req.IgnoreFile)
	}

	if req.Platform != "" {
		args = append(args, "--platform", req.Platform)
	}

	if req.OCILayout != "" {
		args = append(args, "--input", req.OCILayout)
	} else {
		args = append(args, req.ImageRef)
	}

	return args
}

func (run ImageRunner) command(ctx context.Context, out, stderr io.Writer, args ...string) error {
	var said bytes.Buffer

	code, err := run(ctx, out, io.MultiWriter(stderr, &said), args...)
	if err != nil {
		return retry.Permanent(fmt.Errorf("trivy %s: %w", args[0], err))
	}

	if code != 0 {
		return fmt.Errorf("trivy %s exited with status %d: %w", args[0], code, errs.TrivyFailure(said.String()))
	}

	return nil
}
