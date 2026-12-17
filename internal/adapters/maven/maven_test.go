// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package maven_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/internal/adapters/maven"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
	"github.com/stretchr/testify/require"
)

// These tests fake Maven, not its JVM trust-store setup. CI-provided public CA
// variables must not turn them into real Java/keytool integration tests; those
// have explicit environments and certificates in trust_test.go.
func mockMaven(binary string) *maven.Adapter {
	return &maven.Adapter{
		MvnBin: binary,
		Env:    safeexec.EnvWithout(os.Environ(), "CI_SERVER_TLS_CA_FILE", "SSL_CERT_FILE"),
	}
}

func TestEvalExpression_ReturnsTrimmedStdout(t *testing.T) {
	mock := mockbinary.New(t)
	mock.OnPath()
	mock.Add("mvn", `printf '1.2.3-SNAPSHOT\n'`)

	got, err := mockMaven("").EvalExpression(context.Background(), "project.version")
	if err != nil {
		t.Fatalf("EvalExpression: %v", err)
	}

	if want := "1.2.3-SNAPSHOT"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	invs := mock.Invocations("mvn")
	if len(invs) != 1 {
		t.Fatalf("expected 1 invocation, got %d", len(invs))
	}

	want := []string{
		"help:evaluate",
		"-Dexpression=project.version",
		"-q",
		"-DforceStdout",
		"-Daether.connector.http.retryHandler.count=5",
		"-Daether.connector.http.retryHandler.interval=2000",
		"-Daether.connector.http.retryHandler.intervalMax=30000",
		"-Daether.connector.http.retryHandler.serviceUnavailable=429,500,502,503,504",
		"-Daether.connector.basic.threads=3",
	}
	if !slices.Equal(invs[0].Args, want) {
		t.Errorf("args = %v, want %v", invs[0].Args, want)
	}
}

func TestProjectDirectory_BindsLifecycleAndMetadataWithoutGlobalChdir(t *testing.T) {
	mock := mockbinary.New(t)
	mock.OnPath()
	mock.Add("mvn", `pwd`)

	before, err := os.Getwd()
	require.NoError(t, err)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	adapter := mockMaven("")
	adapter.Dir = directory
	metadata, err := adapter.EvalExpression(t.Context(), "project.version")
	require.NoError(t, err)
	require.Equal(t, directory, metadata)

	var output bytes.Buffer
	require.NoError(t, adapter.RunInherit(t.Context(), &output, &output, "install"))
	require.Equal(t, directory, strings.TrimSpace(output.String()))

	after, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestEvalExpression_NonZeroExitIncludesOutput(t *testing.T) {
	m := mockbinary.New(t)
	m.OnPath()
	m.Add("mvn", `printf 'BOOM\n' >&2; exit 1`)

	_, err := mockMaven("").EvalExpression(context.Background(), "project.version")
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("non-zero exit = %v, want ErrValidation", err)
	}

	if !strings.Contains(err.Error(), "BOOM") {
		t.Errorf("error did not include stderr output: %v", err)
	}
}

// TestEvalExpression_RedactsPEMInError pins the redactor on the error
// path: if a future maven plugin echoes private-key material on stderr
// during a failed help:evaluate (extremely unlikely but defended), the
// wrapped error must not propagate the key bytes.
func TestEvalExpression_RedactsPEMInError(t *testing.T) {
	m := mockbinary.New(t)
	m.OnPath()
	m.Add("mvn", `cat <<EOF >&2
-----BEGIN PGP PRIVATE KEY BLOCK-----
NEVER-SHOULD-LEAK
-----END PGP PRIVATE KEY BLOCK-----
EOF
exit 1`)

	_, err := mockMaven("").EvalExpression(context.Background(), "project.version")
	if err == nil {
		t.Fatal("expected error")
	}

	if strings.Contains(err.Error(), "NEVER-SHOULD-LEAK") {
		t.Errorf("redactor missed PEM private-key block; err = %v", err)
	}

	if !strings.Contains(err.Error(), "redacted") {
		t.Errorf("redaction notice missing; err = %v", err)
	}
}

func TestRunInherit_StreamsStdoutAndStderr(t *testing.T) {
	m := mockbinary.New(t)
	m.OnPath()
	m.Add("mvn", `printf 'building\n'; printf 'warn\n' >&2`)

	var stdout, stderr bytes.Buffer
	if err := mockMaven("").RunInherit(context.Background(), &stdout, &stderr, "clean", "package"); err != nil {
		t.Fatalf("RunInherit: %v", err)
	}

	if got := strings.TrimSpace(stdout.String()); got != "building" {
		t.Errorf("stdout = %q, want %q", got, "building")
	}

	if got := strings.TrimSpace(stderr.String()); got != "warn" {
		t.Errorf("stderr = %q, want %q", got, "warn")
	}
}

// TestEvalExpression_ValueIsStdoutAlone covers a JVM notice on stderr. With a
// combined read, "Picked up JAVA_TOOL_OPTIONS: ..." came back as the first
// line of the project version and reached the SBOM subject and the release
// summary; the value is stdout, and stderr travels only on the error.
func TestEvalExpression_ValueIsStdoutAlone(t *testing.T) {
	t.Parallel()

	m := mockbinary.New(t)
	m.Add("mvn", `printf 'Picked up JAVA_TOOL_OPTIONS: -Dfile.encoding=UTF-8\n' >&2; printf '1.2.3'`)

	a := mockMaven(m.Path("mvn"))

	got, err := a.EvalExpression(context.Background(), "project.version")
	if err != nil || got != "1.2.3" {
		t.Fatalf("EvalExpression = %q, %v; want the stdout value alone", got, err)
	}
}

// TestRunInheritIn_RunsInsideTheGivenDirectory: a multi-module release runs
// mvn in the module's directory, so the directory decides which pom is
// built; an empty directory means the current one.
func TestRunInheritIn_RunsInsideTheGivenDirectory(t *testing.T) {
	t.Parallel()

	mock := mockbinary.New(t)
	mock.Add("mvn", `pwd`)

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	if err := mockMaven(mock.Path("mvn")).RunInheritIn(context.Background(), dir, &stdout, &bytes.Buffer{}, "package"); err != nil {
		t.Fatal(err)
	}

	if got := strings.TrimSpace(stdout.String()); got != dir {
		t.Errorf("mvn ran in %q, want %q", got, dir)
	}
}

// A build Maven ends on a transfer from a host it could not reach is an
// unavailable dependency. The same warning before failed tests is not.
func TestRunInherit_ATransferFromAnUnreachedHostIsAnUnavailableDependency(t *testing.T) {
	t.Parallel()

	const (
		warned   = `[WARNING] Could not transfer metadata /.meta/prefixes.txt from/to central (https://repo.maven.apache.org/maven2): repo.maven.apache.org: Temporary failure in name resolution`
		absent   = `[ERROR] 	The following artifacts could not be resolved: org.apache.maven.plugins:maven-resources-plugin:pom:3.5.0 (absent): Could not transfer artifact org.apache.maven.plugins:maven-resources-plugin:pom:3.5.0 from/to central (https://repo.maven.apache.org/maven2): repo.maven.apache.org`
		failures = `[ERROR] Failed to execute goal org.apache.maven.plugins:maven-surefire-plugin:3.5.2:test (default-test) on project app: There are test failures.`
	)

	for ended, want := range map[string]error{absent: errs.ErrDependencyUnavailable, failures: errs.ErrToolFailed} {
		m := mockbinary.New(t)
		m.Add("mvn", `printf '%s\n' '`+warned+`' '[INFO] BUILD FAILURE' '`+ended+`'; exit 1`)

		var stdout bytes.Buffer

		err := mockMaven(m.Path("mvn")).RunInherit(context.Background(), &stdout, &bytes.Buffer{}, "test")
		if err == nil || !errors.Is(err, want) || errs.ExitCodeFromError(err) != errs.ExitCodeFromError(want) {
			t.Errorf("ended on %q: err = %v, want %v", ended, err, want)
		}

		if !strings.Contains(stdout.String(), ended) {
			t.Errorf("Maven's output did not reach the caller: %q", stdout.String())
		}
	}
}

func TestRunInherit_TransportResilienceFlags(t *testing.T) {
	t.Parallel()

	defaultFlags := []string{
		"-Daether.connector.http.retryHandler.count=5",
		"-Daether.connector.http.retryHandler.interval=2000",
		"-Daether.connector.http.retryHandler.intervalMax=30000",
		"-Daether.connector.http.retryHandler.serviceUnavailable=429,500,502,503,504",
		"-Daether.connector.basic.threads=3",
	}

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "install receives default transport resilience flags",
			args: []string{"install", "-DskipTests"},
			want: append([]string{"install", "-DskipTests"}, defaultFlags...),
		},
		{
			name: "clean package receives default transport resilience flags",
			args: []string{"--batch-mode", "clean", "package"},
			want: append([]string{"--batch-mode", "clean", "package"}, defaultFlags...),
		},
		{
			name: "file flag with deploy value is not treated as deploy goal",
			args: []string{"-f", "deploy", "package"},
			want: append([]string{"-f", "deploy", "package"}, defaultFlags...),
		},
		{
			name: "deploy phase never receives transport resilience flags",
			args: []string{"--batch-mode", "deploy", "-Pcentral-release", "-DskipTests"},
			want: []string{"--batch-mode", "deploy", "-Pcentral-release", "-DskipTests"},
		},
		{
			name: "deploy-file goal never receives transport resilience flags",
			args: []string{"--batch-mode", "org.apache.maven.plugins:maven-deploy-plugin:3.2.0:deploy-file", "-Dfile=a.jar"},
			want: []string{"--batch-mode", "org.apache.maven.plugins:maven-deploy-plugin:3.2.0:deploy-file", "-Dfile=a.jar"},
		},
		{
			name: "short deploy:deploy-file never receives transport resilience flags",
			args: []string{"deploy:deploy-file", "-Dfile=a.jar"},
			want: []string{"deploy:deploy-file", "-Dfile=a.jar"},
		},
		{
			name: "site-deploy never receives transport resilience flags",
			args: []string{"site-deploy"},
			want: []string{"site-deploy"},
		},
		{
			name: "explicit retryHandler.count=0 leaves args untouched",
			args: []string{"install", "-Daether.connector.http.retryHandler.count=0"},
			want: []string{"install", "-Daether.connector.http.retryHandler.count=0"},
		},
		{
			name: "explicit retryHandler.count leaves args untouched",
			args: []string{"install", "-Daether.connector.http.retryHandler.count=2"},
			want: []string{"install", "-Daether.connector.http.retryHandler.count=2"},
		},
		{
			name: "explicit basic.threads is preserved while injecting unset retryHandler flags",
			args: []string{"install", "-Daether.connector.basic.threads=1"},
			want: []string{
				"install",
				"-Daether.connector.basic.threads=1",
				"-Daether.connector.http.retryHandler.count=5",
				"-Daether.connector.http.retryHandler.interval=2000",
				"-Daether.connector.http.retryHandler.intervalMax=30000",
				"-Daether.connector.http.retryHandler.serviceUnavailable=429,500,502,503,504",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := mockbinary.New(t)
			m.Add("mvn", ":")

			a := mockMaven(m.Path("mvn"))
			a.RetryDelay = time.Millisecond

			require.NoError(t, a.RunInherit(t.Context(), &bytes.Buffer{}, &bytes.Buffer{}, tc.args...))

			invs := m.Invocations("mvn")
			require.Len(t, invs, 1)
			require.Equal(t, tc.want, invs[0].Args)
		})
	}
}

func TestRunInherit_RetriesTransient429And503AndSucceeds(t *testing.T) {
	t.Parallel()

	counter := filepath.Join(t.TempDir(), "attempts")
	mock := mockbinary.New(t)
	mock.Add("mvn", fmt.Sprintf(`
count=0
if [ -f %[1]q ]; then
	count=$(cat %[1]q)
fi
count=$((count + 1))
printf '%%s' "$count" > %[1]q
if [ "$count" -eq 1 ]; then
	printf '[ERROR] Could not transfer artifact org.example:lib:jar:1.0 from/to central (https://repo.maven.apache.org/maven2): status code: 429, reason phrase: Too Many Requests (429)\n'
	exit 1
fi
if [ "$count" -eq 2 ]; then
	printf '[ERROR] Could not transfer artifact org.example:lib:jar:1.0 from/to central (https://repo.maven.apache.org/maven2): status code: 503, reason phrase: Service Unavailable (503)\n' >&2
	exit 1
fi
printf '[INFO] BUILD SUCCESS\n'
`, counter))

	a := mockMaven(mock.Path("mvn"))
	a.RetryDelay = time.Millisecond

	var stdout, stderr bytes.Buffer

	require.NoError(t, a.RunInherit(t.Context(), &stdout, &stderr, "install", "-DskipTests"))
	require.Len(t, mock.Invocations("mvn"), 3)
	require.Contains(t, stdout.String(), "[INFO] BUILD SUCCESS")
	require.Contains(t, stderr.String(), "attempt 1/3")
	require.Contains(t, stderr.String(), "attempt 2/3")
}

func TestRunInherit_TransientErrorExhaustedReturnsExitError(t *testing.T) {
	t.Parallel()

	m := mockbinary.New(t)
	m.Add("mvn", `printf '[ERROR] Transfer failed: HTTP Status: 429 Too Many Requests\n'; exit 17`)

	a := mockMaven(m.Path("mvn"))
	a.RetryAttempts = 3
	a.RetryDelay = time.Millisecond

	var stdout, stderr bytes.Buffer

	err := a.RunInherit(t.Context(), &stdout, &stderr, "package")
	require.Error(t, err)
	require.Len(t, m.Invocations("mvn"), 3)

	exitErr, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "expected wrapped *exec.ExitError, got %T: %v", err, err)
	require.Equal(t, 17, exitErr.ExitCode())
	require.Contains(t, stderr.String(), "attempt 1/3")
	require.Contains(t, stderr.String(), "attempt 2/3")
	require.NotContains(t, stderr.String(), "attempt 3/3")
}

func TestRunInherit_TransientAndPermanentClassification(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		output    string
		wantRetry bool
	}{
		{"status code 429", `[ERROR] status code: 429, reason phrase: Too Many Requests`, true},
		{"HTTP Status 429", `[ERROR] HTTP Status: 429`, true},
		{"status code 502", `[ERROR] status code: 502, reason phrase: Bad Gateway`, true},
		{"status code 503", `[ERROR] status code: 503, reason phrase: Service Unavailable`, true},
		{"status code 504", `[ERROR] status code: 504, reason phrase: Gateway Timeout`, true},
		{"Too Many Requests", `[ERROR] 429 Too Many Requests`, true},
		{"Service Unavailable", `[ERROR] 503 Service Unavailable`, true},
		{"Bad Gateway", `[ERROR] 502 Bad Gateway`, true},
		{"Gateway Timeout", `[ERROR] 504 Gateway Timeout`, true},
		{"Connection reset", `[ERROR] java.net.SocketException: Connection reset`, true},
		{"Read timed out", `[ERROR] java.net.SocketTimeoutException: Read timed out`, true},
		{"Connect timed out", `[ERROR] java.net.SocketTimeoutException: Connect timed out`, true},
		{"permanent 400", `[ERROR] status code: 400, reason phrase: Bad Request`, false},
		{"permanent 401", `[ERROR] status code: 401, reason phrase: Unauthorized`, false},
		{"permanent 403", `[ERROR] status code: 403, reason phrase: Forbidden`, false},
		{"permanent 404", `[ERROR] status code: 404, reason phrase: Not Found`, false},
		{"compilation error", `[ERROR] COMPILATION ERROR : cannot find symbol`, false},
		{"test failure", "[INFO] BUILD FAILURE\n[ERROR] Failed to execute goal maven-surefire-plugin:3.5.2:test: There are test failures.", false},
		{"warning then test failure", "[WARNING] status code: 503 Service Unavailable\n[INFO] BUILD FAILURE\n[ERROR] Failed to execute goal maven-surefire-plugin:3.5.2:test: There are test failures.", false},
		{"POM validation error", `[ERROR] Non-parseable POM /workspace/pom.xml: expected start tag`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			state := filepath.Join(t.TempDir(), "failed-once")
			mock := mockbinary.New(t)
			mock.Add("mvn", fmt.Sprintf("if [ ! -e %[1]q ]; then : > %[1]q; printf '%%s\\n' %[2]q; exit 1; fi", state, tc.output))

			a := mockMaven(mock.Path("mvn"))
			a.RetryAttempts = 3
			a.RetryDelay = time.Millisecond

			err := a.RunInherit(t.Context(), &bytes.Buffer{}, &bytes.Buffer{}, "test")
			if tc.wantRetry {
				require.NoError(t, err)
				require.Len(t, mock.Invocations("mvn"), 2)

				return
			}

			require.Error(t, err)
			require.Len(t, mock.Invocations("mvn"), 1, "permanent error must not retry")
		})
	}
}

func TestRunInherit_DeployNeverRetriesOnTransient429Or503(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"deploy phase", []string{"--batch-mode", "deploy", "-Pcentral-release"}},
		{"deploy-file goal", []string{"org.apache.maven.plugins:maven-deploy-plugin:3.2.0:deploy-file", "-Dfile=a.jar"}},
		{"explicit retryHandler.count=0", []string{"install", "-Daether.connector.http.retryHandler.count=0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := mockbinary.New(t)
			m.Add("mvn", `printf '[ERROR] status code: 429, reason phrase: Too Many Requests (429)\n'; exit 1`)

			a := mockMaven(m.Path("mvn"))
			a.RetryAttempts = 3
			a.RetryDelay = time.Millisecond

			var stderr bytes.Buffer

			err := a.RunInherit(t.Context(), &bytes.Buffer{}, &stderr, tc.args...)
			require.Error(t, err)
			require.Len(t, m.Invocations("mvn"), 1, "deploy / retry-disabled invocation must never retry")
			require.NotContains(t, stderr.String(), "retrying in")
		})
	}
}

func TestRunInherit_ContextCancellationStopsRetriesImmediately(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	m := mockbinary.New(t)
	m.Add("mvn", `printf '[ERROR] status code: 429, reason phrase: Too Many Requests\n'; exit 1`)

	a := mockMaven(m.Path("mvn"))
	a.RetryAttempts = 3
	a.RetryDelay = time.Minute

	errOut := &cancelOnWrite{cancel: cancel}
	start := time.Now()

	err := a.RunInherit(ctx, &bytes.Buffer{}, errOut, "install")
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 5*time.Second)
	require.Len(t, m.Invocations("mvn"), 1)
}

func TestEvalExpression_RetriesTransient429AndSucceeds(t *testing.T) {
	t.Parallel()

	state := filepath.Join(t.TempDir(), "failed-once")
	m := mockbinary.New(t)
	m.Add("mvn", fmt.Sprintf("if [ ! -e %[1]q ]; then : > %[1]q; printf 'status code: 429 Too Many Requests\\n' >&2; exit 1; fi; printf '2.0.0\\n'", state))

	a := mockMaven(m.Path("mvn"))
	a.RetryAttempts = 3
	a.RetryDelay = time.Millisecond

	got, err := a.EvalExpression(t.Context(), "project.version")
	require.NoError(t, err)
	require.Equal(t, "2.0.0", got)
	require.Len(t, m.Invocations("mvn"), 2)
}

type cancelOnWrite struct {
	cancel context.CancelFunc
}

func (c *cancelOnWrite) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("retrying in")) {
		c.cancel()
	}

	return len(p), nil
}
