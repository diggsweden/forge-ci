// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package security_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	appsecurity "github.com/diggsweden/forge-ci/internal/app/security"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/output"
	domainsecurity "github.com/diggsweden/forge-ci/internal/domain/security"
)

// The stand-in emits the shape of Grype's native output. It does not invoke
// Grype, invent Trivy database evidence, or translate to Trivy JSON just to
// satisfy the current consumers.
type grypeStandIn struct {
	calls []domainsecurity.ImageScanRequest
}

func (g *grypeStandIn) ScanImage(_ context.Context, _, _ io.Writer, request domainsecurity.ImageScanRequest) (domainsecurity.TrivyDatabases, error) {
	g.calls = append(g.calls, request)

	const report = `{
	  "descriptor":{"name":"grype","version":"fixture"},
	  "matches":[{
	    "vulnerability":{"id":"CVE-fixture","severity":"Critical","fix":{"versions":["2.0"],"state":"fixed"}},
	    "artifact":{"name":"fixture-package","version":"1.0","type":"deb"}
	  }]
	}`

	return domainsecurity.TrivyDatabases{}, os.WriteFile(request.ReportPath, []byte(report), 0o600)
}

func TestGrypeStandIn_ReachesBothScanPathsButCannotPassAsTrivy(t *testing.T) {
	t.Run("publication gate", func(t *testing.T) {
		root := t.TempDir()
		scanner := &grypeStandIn{}
		in := appsecurity.ScanContainerInput{
			ImageRef: "registry.example/owner/image:fixture", OCILayout: root, Platform: "linux/amd64",
			JSONFile: filepath.Join(root, "scan.json"), SARIFFile: filepath.Join(root, "scan.sarif"),
			GitLabReportFile: filepath.Join(root, "gitlab.json"), TempRoot: t.TempDir(),
		}
		err := appsecurity.ScanContainer(t.Context(), scanner, io.Discard, io.Discard, output.Annotator{}, in)
		require.ErrorIs(t, err, errs.ErrMalformedInput)
		require.ErrorContains(t, err, "trivy report requires a Results array")
		require.Len(t, scanner.calls, 1)
		require.Equal(t, in.OCILayout, scanner.calls[0].OCILayout)
		require.Equal(t, in.Platform, scanner.calls[0].Platform)
		require.True(t, scanner.calls[0].RequireDatabaseEvidence)

		for _, path := range []string{in.JSONFile, in.SARIFFile, in.GitLabReportFile} {
			require.NoFileExists(t, path)
		}
	})

	t.Run("local image evidence", func(t *testing.T) {
		root := t.TempDir()
		scanner := &grypeStandIn{}
		in := appcontainer.ImageEvidenceInput{OCILayout: root, TrivyOutput: filepath.Join(root, "scan.json")}
		err := appcontainer.ImageEvidence(t.Context(), scanner, nil, io.Discard, io.Discard, in)
		require.ErrorIs(t, err, errs.ErrMalformedInput)
		require.ErrorContains(t, err, "trivy report requires a Results array")
		require.Len(t, scanner.calls, 1)
		require.Equal(t, in.OCILayout, scanner.calls[0].OCILayout)
		require.False(t, scanner.calls[0].RequireDatabaseEvidence)
		require.NoFileExists(t, in.TrivyOutput)
	})
}
