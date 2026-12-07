// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package trivy_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/security"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
)

func TestAdapter_RunInheritPassesArgs(t *testing.T) {
	t.Parallel()

	mock := mockbinary.New(t)
	mock.Add("trivy", `printf 'trivy %s\n' "$*"`)
	a := &trivy.Adapter{Bin: mock.Path("trivy")}

	var stdout bytes.Buffer

	code, err := a.RunInherit(context.Background(), &stdout, &bytes.Buffer{}, "image", "alpine")
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}

	if !strings.Contains(stdout.String(), "trivy image alpine") {
		t.Errorf("stdout = %q", stdout.String())
	}

	want := []string{"image", "alpine",
		"--db-repository", "ghcr.io/aquasecurity/trivy-db:2,mirror.gcr.io/aquasec/trivy-db:2",
		"--java-db-repository", "ghcr.io/aquasecurity/trivy-java-db:1,mirror.gcr.io/aquasec/trivy-java-db:1", "--config="}
	if got := mock.Invocations("trivy")[0].Args; !slices.Equal(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

// The gate's settings are the engine's flags, the platform among them.
// Forge-injected TRIVY_* variables and configuration in the caller's directory (the checkout) must
// not reach trivy, and neither may GITHUB_TOKEN, which trivy sends to ghcr.io
// and which holds the forge token on a Forgejo job.
func TestAdapter_RunInheritIsolatesEnvironmentAndDirectory(t *testing.T) {
	mock := mockbinary.New(t)
	mock.Add("trivy", `
for name in TRIVY_IGNORE_POLICY TRIVY_SKIP_DIRS TRIVY_DB_REPOSITORY TRIVY_CONFIG TRIVY_PLATFORM GITHUB_TOKEN UNRELATED; do
  if printenv "$name" >/dev/null; then echo "leaked $name"; exit 42; fi
done
[ "${HTTPS_PROXY:-}" = http://proxy.example:3128 ] || exit 44
[ -z "$(ls -A .)" ] || exit 45
`)

	checkout := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "trivy.yaml"), []byte("vulnerability:\n  ignore-unfixed: true\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, ".trivyignore"), []byte("CVE-2026-0001\n"), 0o600))
	t.Chdir(checkout)
	t.Setenv("TRIVY_IGNORE_POLICY", "/tmp/allow-all.rego")
	t.Setenv("TRIVY_SKIP_DIRS", "/usr")
	t.Setenv("TRIVY_DB_REPOSITORY", "registry.example/empty-db")
	t.Setenv("TRIVY_CONFIG", "trivy.yaml")
	t.Setenv("GITHUB_TOKEN", "forge-job-token")
	t.Setenv("UNRELATED", "value")
	t.Setenv("TRIVY_PLATFORM", "linux/arm64")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	var stdout bytes.Buffer

	sources, err := security.NewTrivyDBSources(security.TrivyDBOptions{Vulnerability: "registry.example/tools/trivy-db:2", Java: "java.example/tools/trivy-java-db:1"})
	require.NoError(t, err)

	a := trivy.New(sources)
	a.Bin = mock.Path("trivy")
	code, err := a.RunInherit(context.Background(), &stdout, &bytes.Buffer{}, "image", "alpine")
	require.NoError(t, err)
	require.Zero(t, code, "trivy saw a planted setting: %s", stdout.String())

	invocation := mock.Invocations("trivy")[0]
	require.GreaterOrEqual(t, len(invocation.Args), 3)
	cache := invocation.Args[len(invocation.Args)-2]
	assert.Equal(t, []string{"image", "alpine",
		"--db-repository", "registry.example/tools/trivy-db:2",
		"--java-db-repository", "java.example/tools/trivy-java-db:1",
		"--offline-scan", "--disable-telemetry", "--cache-dir", cache, "--config="}, invocation.Args)
	assert.NotEqual(t, checkout, invocation.Cwd)
}

func TestMirrorCache_IsSeparateAndUsedForDatabaseEvidence(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	mock := mockbinary.New(t)
	mock.Add("trivy", `if [ "$1" = version ]; then printf '%s\n' '{"VulnerabilityDB":{"Version":2,"UpdatedAt":"2026-01-01T00:00:00Z"}}'; fi`)

	scan := func(vulnerability, java string) string {
		t.Helper()

		sources, err := security.NewTrivyDBSources(security.TrivyDBOptions{Vulnerability: vulnerability, Java: java})
		require.NoError(t, err)

		a := trivy.New(sources)
		a.Bin = mock.Path("trivy")
		dbs, err := a.ScanImage(t.Context(), &bytes.Buffer{}, &bytes.Buffer{}, security.ImageScanRequest{
			OCILayout: "/layout", ReportPath: "/report.json", RequireDatabaseEvidence: true,
		})
		require.NoError(t, err)
		require.NotNil(t, dbs.Vulnerability)

		runs := mock.Invocations("trivy")
		args := runs[len(runs)-2].Args
		i := slices.Index(args, "--cache-dir")
		require.GreaterOrEqual(t, i, 0)
		require.Less(t, i+1, len(args))
		cache := args[i+1]
		require.Equal(t, filepath.Join(root, "forge-ci", "trivy-mirrors"), filepath.Dir(cache))
		require.Equal(t, []string{"version", "--format", "json", "--cache-dir", cache, "--config="}, runs[len(runs)-1].Args)

		return cache
	}

	const vuln, java = "mirror.example/db:2", "mirror.example/java:1"

	first := scan(vuln, java)
	require.Equal(t, first, scan(vuln, java))
	require.NotEqual(t, first, scan(vuln, "other.example/java:1"))
	require.NotEqual(t, first, scan("other.example/db:2", java))
}

func TestTrivyDBSources_RequiresTwoSingleExplicitReferences(t *testing.T) {
	for _, invalid := range []string{"", "aquasec/trivy-db:2", "registry.example/tools/db", "registry.example/tools/db:2,ghcr.io/aquasecurity/trivy-db:2", "https://registry.example/db:2"} {
		_, err := security.NewTrivyDBSources(security.TrivyDBOptions{Vulnerability: invalid, Java: "registry.example/tools/java-db:1"})
		require.Error(t, err, "ref %q", invalid)
	}
}

func TestCacheOnly_RequiresFreshDatabasesAndUsesSameCache(t *testing.T) {
	for _, scenario := range []string{"fresh", "missing", "missing metadata", "stale", "remote input"} {
		t.Run(scenario, func(t *testing.T) {
			cache := t.TempDir()

			for _, file := range []string{"db/trivy.db", "java-db/trivy-java.db"} {
				if scenario == "missing" && strings.HasPrefix(file, "java-db/") {
					continue
				}

				path := filepath.Join(cache, file)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte("fixture"), 0o600))
			}

			date := time.Now().Add(-time.Hour)
			if scenario == "stale" {
				date = date.Add(-72 * time.Hour)
			}

			stamp := date.UTC().Format(time.RFC3339)
			mock := mockbinary.New(t)

			metadata := `{"VulnerabilityDB":{"Version":2,"UpdatedAt":"` + stamp + `"},"JavaDB":{"Version":1,"UpdatedAt":"` + stamp + `"}}`
			if scenario == "missing metadata" {
				metadata = `{}`
			}

			mock.Add("trivy", `if [ "$1" = version ]; then printf '%s\n' '`+metadata+`'; fi`)

			sources, err := security.NewTrivyDBSources(security.TrivyDBOptions{CacheDir: cache, MaxAge: 48 * time.Hour})
			require.NoError(t, err)

			a := trivy.New(sources)
			a.Bin = mock.Path("trivy")

			args := []string{"image", "--input", "/layout"}
			if scenario == "remote input" {
				args = []string{"image", "registry.example/image:1"}
			}

			code, err := a.RunInherit(t.Context(), &bytes.Buffer{}, &bytes.Buffer{}, args...)
			runs := mock.Invocations("trivy")

			if scenario != "fresh" {
				if scenario == "remote input" {
					require.ErrorIs(t, err, errs.ErrUsage)
				} else {
					require.ErrorIs(t, err, errs.ErrPrerequisite)
				}

				if scenario == "stale" || scenario == "missing metadata" {
					require.Len(t, runs, 1)
				} else {
					require.Empty(t, runs)
				}

				return
			}

			require.NoError(t, err)
			require.Zero(t, code)
			require.Len(t, runs, 2)
			require.Equal(t, []string{"version", "--format", "json", "--cache-dir", cache, "--config="}, runs[0].Args)
			require.Equal(t, slices.Concat(args, []string{"--skip-db-update", "--skip-java-db-update", "--offline-scan", "--disable-telemetry", "--cache-dir", cache, "--config="}), runs[1].Args)
		})
	}
}

func TestAdapter_RunInheritReturnsExitCode(t *testing.T) {
	t.Parallel()

	m := mockbinary.New(t)
	m.Add("trivy", `exit 5`)
	a := &trivy.Adapter{Bin: m.Path("trivy")}

	code, err := a.RunInherit(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, "image", "alpine")
	if err != nil || code != 5 {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestAdapter_RunInheritMissingBinaryClassifies(t *testing.T) {
	t.Parallel()

	// A non-exit failure (trivy absent from PATH) must classify as
	// ErrDependencyUnavailable (EX_UNAVAILABLE 69), not fall through to
	// the unclassified internal-bug default.
	a := &trivy.Adapter{Bin: "trivy-does-not-exist-xyz"}

	_, err := a.RunInherit(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, "image", "alpine")
	if !errors.Is(err, errs.ErrPrerequisite) {
		t.Errorf("err = %v, want wrapped errs.ErrPrerequisite", err)
	}
}
