// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package security_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	appsecurity "github.com/diggsweden/forge-ci/internal/app/security"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/output"
	domainsecurity "github.com/diggsweden/forge-ci/internal/domain/security"
)

// TestTrivyAirgapFinding is an operator-run acceptance test. The runner must
// enforce egress outside this process; the test does not stage any fixtures.
func TestTrivyAirgapFinding(t *testing.T) {
	cache := os.Getenv("FORGE_CI_TEST_TRIVY_CACHE")
	vulnDB := os.Getenv("FORGE_CI_TEST_TRIVY_VULN_DB")

	javaDB := os.Getenv("FORGE_CI_TEST_TRIVY_JAVA_DB")
	if cache == "" && vulnDB == "" && javaDB == "" {
		t.Skip("set the staged cache or both internal Trivy mirror references")
	}

	bin := os.Getenv("FORGE_CI_TEST_TRIVY_BIN")
	layout := os.Getenv("FORGE_CI_TEST_TRIVY_LAYOUT")
	finding := os.Getenv("FORGE_CI_TEST_TRIVY_FINDING")

	require.True(t, filepath.IsAbs(bin), "set FORGE_CI_TEST_TRIVY_BIN to pinned Trivy")
	require.True(t, filepath.IsAbs(layout), "set FORGE_CI_TEST_TRIVY_LAYOUT to a local OCI layout")
	require.NotEmpty(t, finding, "set FORGE_CI_TEST_TRIVY_FINDING to a known blocking advisory ID")
	t.Chdir(t.TempDir()) // Do not load exceptions from the calling checkout.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	settings := domainsecurity.TrivyDBOptions{Vulnerability: vulnDB, Java: javaDB, CacheDir: cache}
	if cache != "" {
		var err error

		settings.MaxAge, err = time.ParseDuration(os.Getenv("FORGE_CI_TEST_TRIVY_DB_MAX_AGE"))
		require.NoError(t, err, "set FORGE_CI_TEST_TRIVY_DB_MAX_AGE, for example 48h")
	}

	sources, err := domainsecurity.NewTrivyDBSources(settings)
	require.NoError(t, err)

	scanner := trivy.New(sources)
	scanner.Bin = bin

	ctx, cancel := context.WithTimeout(enforcingVulnerabilities(t.Context()), 32*time.Minute)
	defer cancel()

	files := appsecurity.ScanContainerInput{
		ImageRef: "local acceptance fixture", OCILayout: layout, Severity: "HIGH",
		JSONFile: "scan.json", SARIFFile: "scan.sarif", GitLabReportFile: "gitlab.json", TempRoot: t.TempDir(),
	}

	var diagnostic bytes.Buffer

	err = appsecurity.ScanContainer(ctx, scanner, &diagnostic, &diagnostic, output.Annotator{}, files)
	require.ErrorIs(t, err, errs.ErrValidation, diagnostic.String())
	require.Regexp(t, `blocking container (vulnerability|vulnerabilities)\b`, err.Error(), diagnostic.String())
	raw, err := os.ReadFile(files.JSONFile)
	require.NoError(t, err, diagnostic.String())
	report, err := domainsecurity.ParseTrivyReport(raw)
	require.NoError(t, err)

	matched := false

	for _, target := range report.Results {
		for _, vulnerability := range target.Vulnerabilities {
			severity := strings.ToUpper(vulnerability.Severity)
			blocks := severity == "CRITICAL" || (severity == "HIGH" && vulnerability.FixedVersion != "")
			matched = matched || (vulnerability.VulnerabilityID == finding && blocks)
		}
	}

	require.True(t, matched, "expected blocking advisory %s in the real report", finding)
	require.FileExists(t, files.SARIFFile)
	require.FileExists(t, files.GitLabReportFile)
	t.Logf("confirmed blocking advisory %s and all three reports", finding)

	if clean := os.Getenv("FORGE_CI_TEST_TRIVY_CLEAN_LAYOUT"); clean != "" {
		t.Run("clean", func(t *testing.T) {
			require.True(t, filepath.IsAbs(clean), "set FORGE_CI_TEST_TRIVY_CLEAN_LAYOUT to a local OCI layout")

			cleanFiles := files
			cleanFiles.OCILayout = clean

			diagnostic.Reset()
			err := appsecurity.ScanContainer(ctx, scanner, &diagnostic, &diagnostic, output.Annotator{}, cleanFiles)
			require.NoError(t, err, diagnostic.String())
			body, err := os.ReadFile(cleanFiles.JSONFile)
			require.NoError(t, err)
			cleanReport, err := domainsecurity.ParseTrivyReport(body)
			require.NoError(t, err)

			for _, result := range cleanReport.Results {
				require.Empty(t, result.Vulnerabilities)
			}

			require.FileExists(t, cleanFiles.SARIFFile)
			require.FileExists(t, cleanFiles.GitLabReportFile)
		})
	}

	if cache != "" {
		for _, tc := range []struct {
			name, dir, diagnostic string
			age                   time.Duration
		}{
			{"missing", t.TempDir(), "requires a staged db/trivy.db", settings.MaxAge},
			{"stale", cache, "outside the allowed age", time.Nanosecond},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, path := range []string{files.JSONFile, files.SARIFFile, files.GitLabReportFile} {
					require.NoError(t, os.WriteFile(path, []byte("old report\n"), 0o600))
				}

				sources, err := domainsecurity.NewTrivyDBSources(domainsecurity.TrivyDBOptions{CacheDir: tc.dir, MaxAge: tc.age})
				require.NoError(t, err)

				scanner := trivy.New(sources)
				scanner.Bin = bin
				err = appsecurity.ScanContainer(ctx, scanner, io.Discard, io.Discard, output.Annotator{}, files)
				require.ErrorIs(t, err, errs.ErrPrerequisite)
				require.ErrorContains(t, err, tc.diagnostic)

				for _, path := range []string{files.JSONFile, files.SARIFFile, files.GitLabReportFile} {
					require.NoFileExists(t, path)
				}
			})
		}
	}
}
