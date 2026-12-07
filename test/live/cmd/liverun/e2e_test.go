// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

// These tests drive the built launcher offline: a fake go on PATH records
// its argv and plays the build roles, the live tools' Go command it builds
// is a fake that records its argv and plays the preflight, and the compiled
// suite is a fake with a configurable output and status. No lab or network
// is touched; the classifier cases have the fake preflight hand
// classify-run and rerun-rows to the real one, built offline with real Go.
// What the launcher decides is tested on its parts beside this file; these
// tests pin what only a whole run shows: the order of the steps, the
// redacted log, the status surviving the logger and the run lock.

// liveCommandBound only catches a hang; a run finishes in well under a second.
const liveCommandBound = 2 * time.Minute

// noRunLock is the fakes' check that the launcher handed its child no copy
// of a run lock, on any descriptor: none of the process's open files is a
// live lock under XDG_STATE_HOME. A descriptor's link is the resolved path,
// so the state directory is resolved too.
const noRunLock = `noRunLock() {
  local fd state
  state=$(readlink -f -- "$XDG_STATE_HOME")
  for fd in "/proc/$$/fd"/*; do
    if [[ "$(readlink -- "$fd")" == "$state"/forge-ci/live*.lock ]]; then
      printf '%s: a run lock descriptor (%s) reached it\n' "$0" "${fd##*/}" >&2
      exit 98
    fi
  done
}
`

const fakeGoScript = `#!/usr/bin/env bash
set -euo pipefail
` + noRunLock + `# The layer build comes through scripts/ci/engine-binary.sh, which runs go
# in a closed environment and from the repository root: it is played, and
# not recorded.
if [[ -n "${FAKE_GO_ARGV:-}" ]]; then printf '%s\n' "$*" >>"$FAKE_GO_ARGV"; fi
if [[ "$1" == -C ]]; then shift 2; fi
case "$1" in
env)
  [[ "$2" == GOVERSION ]] || exit 99
  printf '%s\n' 'FAKE_PINNED_GO'
  ;;
build)
  output='' package="${*: -1}"
  while (($#)); do
    if [[ "$1" == -o ]]; then output=$2; break; fi
    shift
  done
  if [[ "$package" == ./test/live/internal/livetest/preflight ]]; then
    cp -- "$FAKE_PREFLIGHT" "$output"
  else
    printf '#!/usr/bin/env sh\nexit 0\n' >"$output"
  fi
  chmod 700 "$output"
  ;;
test)
  if [[ "$2" != -c ]]; then
    # The hosted GitHub trial: record the go settings as handed to go, each
    # entry, for a Go program reads the first of a name.
    while IFS= read -r -d '' entry; do
      case "$entry" in GOTOOLCHAIN=* | GOPROXY=* | GOSUMDB=*) printf 'environ %s\n' "$entry" >>"$FAKE_GO_ARGV" ;; esac
    done </proc/$$/environ
    exit 0
  fi
  noRunLock
  [[ "$2" == -c ]] || exit 99
  while [[ "$1" != -o ]]; do shift; done
  while IFS= read -r package; do
    output="${2%/}/${package##*/}.test"
    printf '%s\n' "$FAKE_GO_SUITE" >"$output"
    chmod 700 "$output"
  done <<<"$FAKE_GO_PACKAGE"
  ;;
list)
  printf '%s\n' "$FAKE_GO_PACKAGE"
  ;;
*) exit 99 ;;
esac
`

// fakePreflightScript plays the live tools' Go command, which the launcher
// builds once through the fake go, and records its argv beside go's.
const fakePreflightScript = `#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${FAKE_GO_ARGV:-}" ]]; then printf '%s\n' "preflight${*:+ $*}" >>"$FAKE_GO_ARGV"; fi
if [[ "${1:-}" == classify-run ]]; then
  if [[ -n "${FAKE_REAL_CLASSIFIER:-}" ]]; then
    exec "$FAKE_REAL_CLASSIFIER" classify-run "$2" "$3"
  fi
  case "$2" in
    0) printf '%s\n' "${FAKE_LIVE_CLASSIFICATION:-0 passed}" ;;
    130) printf '130 interrupted\n' ;;
    *) printf '%s failed\n' "$2" ;;
  esac
elif [[ "${1:-}" == test-timeout ]]; then
  printf '%s\n' 3h
elif [[ "${1:-}" == full-release-headroom ]]; then
  [[ -z "${FAKE_HEADROOM_REFUSES:-}" ]] || { printf "live preflight: a run of the full set needs Forge Lab's full-release host check to pass\n" >&2; exit 1; }
  printf 'full-release headroom: fake\n'
elif [[ "${1:-}" == runner-arch ]]; then
  printf '%s\n' arm64
elif [[ "${1:-}" == prepared-source ]]; then
  [[ -z "${FAKE_PREPARED_REFUSES:-}" ]] || exit 2
elif [[ "${1:-}" == run-scope ]]; then
  case "${LAB_ENDPOINTS:-}" in
    '' | *,*) printf 'all\n' ;;
    gitlab) printf 'gitlab gitlab forgeci\n' ;;
    *) printf 'forgejo %s forgeci\n' "$LAB_ENDPOINTS" ;;
  esac
elif [[ "${1:-}" == focused-rows ]]; then
  # A refusal, whatever its status, is the launcher's usage error.
  [[ -z "${FAKE_FOCUSED_ROWS_REFUSED:-}" ]] || { printf 'focused-rows: the run pattern selects no row\n' >&2; exit 1; }
  [[ -z "${FAKE_FOCUSED_ROWS:-}" ]] || printf '%s\n' "$FAKE_FOCUSED_ROWS"
elif [[ "${1:-}" == focused-scenarios || "${1:-}" == focused-skip ]]; then
  printf '\n'
elif [[ "${1:-}" == rerun-rows ]]; then
  [[ -z "${FAKE_REAL_CLASSIFIER:-}" ]] || exec "$FAKE_REAL_CLASSIFIER" rerun-rows "$2"
else
  printf '%s\n' "$FAKE_PREFLIGHT_REPORT"
fi
`

const fakeCompiledSuite = `#!/usr/bin/env bash
set -euo pipefail
` + noRunLock + `noRunLock
printf 'suite %s\n' "$*" >>"$FAKE_GO_ARGV"
env >"$FAKE_GO_ENV"
if [[ "$PWD" == "${FAKE_GO_SECOND_PACKAGE:-}" ]]; then
  printf '%s\n' "${FAKE_GO_SECOND_OUTPUT:-}"
else
  printf '%s\n' "${FAKE_GO_TEST_OUTPUT:-}"
fi
exit "${FAKE_GO_TEST_STATUS:-0}"
`

// e2eRun is one offline invocation of the launcher with its owned state.
type e2eRun struct {
	// repo is the launcher's repository: this one unless a test names one.
	repo         string
	evidenceRoot string
	stateHome    string
	argvFile     string
	envFile      string
	env          []string
}

// newRun prepares a hermetic environment: fake go first on PATH, the real
// host utilities the launcher and engine-binary.sh need after it, and owned
// HOME, XDG, evidence and temporary directories. extraEnv adds FAKE_*
// settings.
func newRun(t *testing.T, extraEnv ...string) e2eRun {
	t.Helper()
	fakeDir := t.TempDir()

	_, version, found := strings.Cut(string(reporoot.ReadFile(t, "go.mod")), "\ngo ")
	if !found {
		t.Fatal("go.mod does not pin a Go version")
	}

	version, _, _ = strings.Cut(version, "\n")
	mockbinary.WriteExecutable(t, filepath.Join(fakeDir, "go"), []byte(strings.ReplaceAll(fakeGoScript, "FAKE_PINNED_GO", "go"+version)))
	mockbinary.WriteExecutable(t, filepath.Join(fakeDir, "fake-preflight"), []byte(fakePreflightScript))

	hostDir := t.TempDir()

	for _, utility := range []string{"sh", "env", "git", "date", "mktemp", "cut", "chmod", "cp", "rm", "dirname", "readlink", "sleep"} {
		resolved, err := exec.LookPath(utility)
		if err != nil {
			t.Fatalf("host utility %s: %v", utility, err)
		}

		if err := os.Symlink(resolved, filepath.Join(hostDir, utility)); err != nil {
			t.Fatal(err)
		}
	}

	state := t.TempDir()
	run := e2eRun{
		evidenceRoot: filepath.Join(state, "evidence"),
		stateHome:    t.TempDir(),
		argvFile:     filepath.Join(state, "go-argv"),
		envFile:      filepath.Join(state, "go-env"),
	}
	run.env = append([]string{
		"PATH=" + fakeDir + string(os.PathListSeparator) + testenv.GNUPath(t,
			"bash", "sed", "install", "find", "sha256sum") + string(os.PathListSeparator) + hostDir,
		"HOME=" + t.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"XDG_STATE_HOME=" + run.stateHome,
		"TMPDIR=" + t.TempDir(),
		"LC_ALL=C",
		"FORGE_CI_LIVE_EVIDENCE_ROOT=" + run.evidenceRoot,
		"FAKE_GO_ARGV=" + run.argvFile,
		"FAKE_GO_ENV=" + run.envFile,
		"FAKE_GO_PACKAGE=" + t.TempDir(),
		"FAKE_GO_SUITE=" + fakeCompiledSuite,
		"FAKE_PREFLIGHT_REPORT=" + fakePreflightReport,
		"FAKE_PREFLIGHT=" + filepath.Join(fakeDir, "fake-preflight"),
	}, extraEnv...)

	return run
}

// preparedEnv is the prepared.env of preparedDir.
const preparedEnv = "PREPARED_COMMIT=0123456789abcdef0123456789abcdef01234567\n"

// preparedDir is a prepared directory holding only its prepared.env, which a
// run hashes into its header.
func preparedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "prepared.env"), []byte(preparedEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	return dir
}

// exec runs the launcher, as run-live-tests.sh does, and returns its
// stdout, stderr and exit status. Its state directory is gone after it.
func (run e2eRun) exec(t *testing.T, args ...string) (string, string, int) {
	t.Helper()

	state := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), liveCommandBound)
	defer cancel()

	repo := run.repo
	if repo == "" {
		repo = reporoot.Path(t)
	}

	command := exec.CommandContext(ctx, buildTool(t, "liverun"), append([]string{"--repo=" + repo, "--state=" + state}, args...)...)
	command.Env = run.env

	var out, errOut strings.Builder

	command.Stdout = &out
	command.Stderr = &errOut
	err := command.Run()
	status := 0

	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		status = exit.ExitCode()
	default:
		t.Fatalf("run launcher: %v", err)
	}

	if ctx.Err() != nil {
		t.Fatalf("launcher hung\nstdout:\n%s\nstderr:\n%s", out.String(), errOut.String())
	}

	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the launcher left its state directory: %v", err)
	}

	return out.String(), errOut.String(), status
}

// goCalls returns the argv the fake go, the fake live tools and the compiled
// suite recorded, after the build of the live tools, which must come first.
func (run e2eRun) goCalls(t *testing.T) []string {
	t.Helper()

	body, err := os.ReadFile(run.argvFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}

	calls := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	if !strings.HasPrefix(calls[0], "build -buildvcs=false -o ") || !strings.HasSuffix(calls[0], "/preflight ./test/live/internal/livetest/preflight") {
		t.Fatalf("the live tools are not built first, once:\n%s", strings.Join(calls, "\n"))
	}

	calls = calls[1:]
	if slices.ContainsFunc(calls, func(call string) bool { return strings.HasSuffix(call, " ./test/live/internal/livetest/preflight") }) {
		t.Fatalf("the live tools are built more than once:\n%s", strings.Join(calls, "\n"))
	}

	return calls
}

// goTestEnv returns the environment the compiled suite saw.
func (run e2eRun) goTestEnv(t *testing.T) map[string]string {
	t.Helper()

	body, err := os.ReadFile(run.envFile)
	if err != nil {
		t.Fatal(err)
	}

	env := map[string]string{}

	for line := range strings.SplitSeq(strings.TrimSuffix(string(body), "\n"), "\n") {
		name, value, _ := strings.Cut(line, "=")
		env[name] = value
	}

	return env
}

// logFile returns the path of the one live-run.log under the evidence root
// and its body.
func (run e2eRun) logFile(t *testing.T) (string, string) {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(run.evidenceRoot, "20??????T??????Z-*", "live-run.log"))
	if err != nil {
		t.Fatal(err)
	}

	if len(matches) != 1 {
		t.Fatalf("want exactly one live-run.log, got %v", matches)
	}

	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}

	return matches[0], string(raw)
}

func requireNoEvidence(t *testing.T, run e2eRun) {
	t.Helper()

	if _, err := os.Stat(run.evidenceRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence root was created: stat err %v", err)
	}
}

// fakePreflightReport stands in for what the real preflight prints on
// acceptance. The launcher must show it and keep it in the log.
const fakePreflightReport = "live preflight: 2 provider(s), generation fake-generation, namespace fci-\n\n" +
	"generation fake-generation\n" +
	"identity for fci-: run=fake-generation|targets=forgejo@https://forgejo.compose.forgelab:8443/fixture-user#resources=fci-"

// fakeSuiteOutput is what the compiled fixture prints: ordinary verbose output
// with credential-shaped lines, including a colored GitLab field separator.
const fakeSuiteOutput = "=== RUN TestFake\ntoken glpat-ABCDEFGHIJKLMNOPQRSTUVWX\nAuthorization: Bearer abc.def\ntoken\x1b[0;m=inert-ansi-secret\n--- PASS: TestFake\nok\tfake\t0.01s" // gitleaks:allow -- synthetic redaction canaries.

// admission is the preflight the launcher asks for before it locks, in order.
var admission = []string{"preflight test-timeout", "preflight", "preflight host-tools", "preflight full-release-headroom", "preflight run-scope"}

func TestLauncher_HappyPathRunsTheSuiteAndKeepsARedactedLog(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args     []string
		wantTest string
		scenario string
	}{
		"full":    {[]string{"full"}, "suite -test.paniconexit0 -test.count=1 -test.timeout=3h -test.v", `scenario=""`},
		"focused": {[]string{"focused", "TestConformance/Publish"}, "suite -test.paniconexit0 -test.count=1 -test.timeout=3h -test.v -test.run TestConformance/Publish", `scenario="TestConformance/Publish"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := newRun(t, "FAKE_GO_TEST_OUTPUT="+fakeSuiteOutput,
				"FORGE_CI_LIVE_CONSUMER=/absolute/consumer", "FORGE_CI_LIVE_CONSUMER_EVENT=release", "FORGE_CI_LIVE_CONSUMER_VISIBILITY=private")

			stdout, stderr, status := run.exec(t, tc.args...)
			if status != 0 {
				t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
			}

			requireGoCalls(t, run.goCalls(t), tc.wantTest)
			requireHandover(t, run.goTestEnv(t), tc.args[0])

			// A consumer recipe's inputs are in the log, so the run can be repeated from it.
			logPath := requireRedactedLog(t, run, stdout, "profile="+tc.args[0], tc.scenario, fakePreflightReport+"\n",
				`forge_ci_live_consumer="/absolute/consumer"`+"\n", `forge_ci_live_consumer_event="release"`+"\n", `forge_ci_live_consumer_visibility="private"`+"\n")
			if !strings.HasPrefix(stdout, fakePreflightReport+"\n") ||
				!strings.Contains(stdout, "\nlive: building runner binaries for linux/arm64, the lab runners architecture\n") {
				t.Fatalf("stdout does not start with the preflight report and name the runner architecture:\n%s", stdout)
			}

			if !strings.HasSuffix(stdout, "Live result: passed\nLive log: "+logPath+" (retained for 5 days)\n") {
				t.Fatalf("stdout does not end with the verdict and the log line:\n%s", stdout)
			}
		})
	}
}

// requireGoCalls requires the admission, the runner architecture, the
// product builds, test compilation, package discovery, direct suite
// execution and the Go classification, in that order.
func requireGoCalls(t *testing.T, calls []string, wantTest string) {
	t.Helper()

	if len(calls) != len(admission)+10 || !slices.Equal(calls[:len(admission)], admission) {
		t.Fatalf("go calls:\n%s", strings.Join(calls, "\n"))
	}

	calls = calls[len(admission):]
	if calls[0] != "preflight runner-arch" || calls[8] != wantTest || !strings.HasPrefix(calls[9], "preflight classify-run 0 ") {
		t.Fatalf("go calls:\n%s", strings.Join(calls, "\n"))
	}

	for index, target := range []string{
		"forge-ci-host ./cmd/forge-ci",
		"forge-ci-runner ./cmd/forge-ci",
		"credential-proxy ./test/live/internal/livetest/credentialproxy",
		"probe-json ./test/live/internal/livetest/probejson",
	} {
		if call := calls[1+index]; !strings.HasPrefix(call, "build -trimpath -buildvcs=false -o ") || !strings.HasSuffix(call, "/"+target) {
			t.Fatalf("build call %d: %q", index, call)
		}
	}

	if !strings.HasPrefix(calls[5], "build -trimpath -buildvcs=false -ldflags=-s -w -o ") ||
		!strings.HasSuffix(calls[5], "/cargo-cache-probe ./test/live/internal/livetest/cargocacheprobe") {
		t.Fatalf("cache probe build call: %q", calls[5])
	}

	if !strings.HasPrefix(calls[6], "test -c -tags=live -buildvcs=false -o ") ||
		!strings.HasSuffix(calls[6], "/tests/ ./test/live/internal/livetest/... ./test/live/conformance ./test/live/githubconsumer") ||
		!strings.HasPrefix(calls[7], "list -tags=live -f ") || !strings.HasSuffix(calls[7], " ./test/live/internal/livetest/... ./test/live/conformance ./test/live/githubconsumer") {
		t.Fatalf("test compilation/discovery calls: %v", calls[6:8])
	}
}

// requireHandover requires the profile and the built binaries to have reached
// the suite's environment.
func requireHandover(t *testing.T, env map[string]string, profile string) {
	t.Helper()

	if env["FORGE_CI_LIVE_PROFILE"] != profile || env["FORGE_CI_LIVE_TEST_TIMEOUT"] != "3h" {
		t.Fatalf("FORGE_CI_LIVE_PROFILE=%q FORGE_CI_LIVE_TEST_TIMEOUT=%q", env["FORGE_CI_LIVE_PROFILE"], env["FORGE_CI_LIVE_TEST_TIMEOUT"])
	}

	for _, name := range []string{"FORGE_CI_LIVE_BIN", "FORGE_CI_LIVE_RUNNER_BIN", "FORGE_CI_LIVE_CREDENTIAL_PROXY_BIN", "FORGE_CI_LIVE_PROBE_JSON_BIN",
		"FORGE_CI_LIVE_CARGO_CACHE_PROBE_BIN", "FORGE_CI_LIVE_LAYER_BIN", "FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR"} {
		if !filepath.IsAbs(env[name]) {
			t.Fatalf("%s=%q is not an absolute path", name, env[name])
		}
	}

	if !container.ValidSHA256Hex(env["FORGE_CI_LIVE_RUNNER_SHA256"]) {
		t.Fatalf("FORGE_CI_LIVE_RUNNER_SHA256=%q", env["FORGE_CI_LIVE_RUNNER_SHA256"])
	}
}

// requireRedactedLog requires a private log holding the metadata header and
// the suite output with the credentials redacted, and returns its path.
func requireRedactedLog(t *testing.T, run e2eRun, stdout string, header ...string) string {
	t.Helper()
	logPath, log := run.logFile(t)

	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}

	if mode := info.Mode().Perm(); mode&0o177 != 0 {
		t.Fatalf("log mode %o is wider than 0600", mode)
	}

	for _, want := range append(header, "started_at=", "source_commit=", "--- PASS: TestFake", "ok\tfake") {
		if !strings.Contains(log, want) {
			t.Fatalf("log lacks %q:\n%s", want, log)
		}
	}

	for _, secret := range []string{"glpat-ABCDEFGHIJKLMNOPQRSTUVWX", "abc.def", "inert-ansi-secret"} { // gitleaks:allow -- synthetic redaction canaries.
		if strings.Contains(log, secret) || strings.Contains(stdout, secret) {
			t.Fatalf("secret %q leaked\nlog:\n%s\nstdout:\n%s", secret, log, stdout)
		}
	}

	if !strings.Contains(log, "token [REDACTED]") || !strings.Contains(log, "Authorization: Bearer [REDACTED]") || !strings.Contains(log, "token=[REDACTED]") {
		t.Fatalf("log lacks the redaction markers:\n%s", log)
	}

	return logPath
}

func TestLauncher_PropagatesTheSuiteStatus(t *testing.T) {
	t.Parallel()
	run := newRun(t, "FAKE_GO_TEST_STATUS=7", "FAKE_GO_TEST_OUTPUT=FAIL fake")

	stdout, stderr, status := run.exec(t, "full")
	if status != 7 {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	if _, log := run.logFile(t); !strings.Contains(log, "FAIL fake") {
		t.Fatalf("log lacks the suite output:\n%s", log)
	}

	if !strings.Contains(stdout, "Live result: failed\n") {
		t.Fatalf("stdout lacks the failed verdict:\n%s", stdout)
	}
}

// A run whose scenarios all skipped is not a pass: the verdict reads the
// results, not the exit status.
func TestLauncher_ReportsTheClassifiersVerdict(t *testing.T) {
	t.Parallel()
	run := newRun(t, "FAKE_GO_TEST_OUTPUT=PASS", "FAKE_LIVE_CLASSIFICATION=1 skipped: no scenario ran; the log says why")

	stdout, stderr, status := run.exec(t, "focused", "TestTrial")
	if status != 1 || !strings.Contains(stdout, "Live result: skipped: no scenario ran; the log says why\n") {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}
}

// liveTools are the live tools' command and the launcher, built once for
// the package's tests with real Go, before a test installs the fake Go, into
// the directory TestMain makes for them and removes: a test's own TempDir
// ends with that test.
var liveTools struct {
	once  sync.Once
	dir   string
	err   error
	paths map[string]string
}

func buildTool(t *testing.T, name string) string {
	t.Helper()

	liveTools.once.Do(func() {
		goBin, err := exec.LookPath("go")
		if err != nil {
			liveTools.err = err

			return
		}

		liveTools.paths = map[string]string{}

		for tool, pkg := range map[string]string{"liverun": "./test/live/cmd/liverun", "preflight": "./test/live/internal/livetest/preflight"} {
			ctx, cancel := context.WithTimeout(context.Background(), liveCommandBound)
			output := filepath.Join(liveTools.dir, tool)

			command := exec.CommandContext(ctx, goBin, "build", "-buildvcs=false", "-o", output, pkg)
			command.Dir = reporoot.Path(t)

			command.Env = withEnv(os.Environ(), offlineGo...)

			body, err := command.CombinedOutput()

			cancel()

			if err != nil {
				liveTools.err = fmt.Errorf("build %s offline: %w\n%s", pkg, err, body)

				return
			}

			liveTools.paths[tool] = output
		}
	})

	if liveTools.err != nil {
		t.Fatal(liveTools.err)
	}

	return liveTools.paths[name]
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "forge-ci-liverun-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	liveTools.dir = dir
	code := m.Run()

	_ = os.RemoveAll(dir)

	os.Exit(code)
}

func TestLauncher_RealClassifierRequiresRegisteredScenario(t *testing.T) {
	t.Parallel()

	classifier := buildTool(t, "preflight")

	for _, tc := range []struct {
		name, output string
		want         int
	}{
		{"offline pass and live skip", "=== RUN   TestTrial\nFORGE_CI_LIVE_SCENARIO TestTrial\n=== RUN   TestOffline\n--- PASS: TestOffline (0s)\n--- SKIP: TestTrial (0s)", 1},
		{"offline only", "=== RUN   TestOffline\n--- PASS: TestOffline (0s)", 1},
		{"real leaf", "=== RUN   TestTrial\nFORGE_CI_LIVE_SCENARIO TestTrial\n=== RUN   TestTrial/child\n--- PASS: TestTrial/child (0s)\n--- PASS: TestTrial (0s)", 0},
		{"quoted result and skipped root", "=== RUN   TestTrial\nFORGE_CI_LIVE_SCENARIO TestTrial\n    trial_test.go:10: captured output:\n        --- PASS: TestTrial/reported-child (0s)\n--- SKIP: TestTrial (0s)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := newRun(t, "FAKE_REAL_CLASSIFIER="+classifier, "FAKE_GO_TEST_OUTPUT="+tc.output)

			stdout, stderr, status := run.exec(t, "focused", "TestTrial|TestOffline")
			if status != tc.want {
				t.Fatalf("status=%d, want=%d\n%s\n%s", status, tc.want, stdout, stderr)
			}

			_, log := run.logFile(t)
			begin := strings.Index(log, "FORGE_CI_LIVE_PACKAGE_BEGIN ")
			body := strings.Index(log, tc.output)

			end := strings.Index(log, "FORGE_CI_LIVE_PACKAGE_END ")
			if begin < 0 || body <= begin || end <= body {
				t.Fatalf("suite output is not bounded by package records:\n%s", log)
			}
		})
	}
}

// fakeRerunSuite is a compiled suite whose rows end by their names. A row
// "flaky" fails its first process on a dependency the engine could not reach
// and passes its second, "defect" fails on another engine error, and any
// other row passes. Each process records where it would keep its job logs.
const fakeRerunSuite = `#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == -test.list ]]; then printf 'TestTrial\n'; exit 0; fi
printf 'suite %s\njob-logs %s\n' "$*" "$FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR" >>"$FAKE_GO_ARGV"
begin() { printf '=== RUN   TestTrial\nFORGE_CI_LIVE_SCENARIO TestTrial\n=== RUN   TestTrial/row\n=== RUN   TestTrial/row/private\n'; }
trace() {
  printf '    layer_test.go:210: failure   job "Build: image"\n    layer_test.go:226: job "Build: image" log (tail):\n        %s\n        %s\n' "$1" "${2:-exitcode '69': failure}"
  printf 'FORGE_CI_LIVE_CONCLUSION TestTrial/row/private\n    layer_test.go:321: run 7 of release.yml ended "failure", want success\n'
}
ended() { printf '        --- %s: TestTrial/row/private (1.00s)\n    --- %s: TestTrial/row (1.00s)\n--- %s: TestTrial (1.00s)\n%s\n' "$1" "$1" "$1" "$1"; }
unreached='2026-11-11T12:23:38.9347345Z Error: download t.tar.gz: dial tcp: lookup github.com on 10.201.0.1:53: i/o timeout: dependency unavailable'
case "$*" in
*-test.skip*) printf 'testing: warning: no tests to run\nPASS\n'; exit 0 ;;
*flaky*)
  seen=0
  while IFS= read -r call; do [[ "$call" != suite*flaky* ]] || seen=$((seen + 1)); done <"$FAKE_GO_ARGV"
  begin
  if [[ "$seen" -gt 1 ]]; then ended PASS; exit 0; fi
  trace "$unreached"
  ;;
*defect*) begin; trace 'Error: artifact build-dist not found' "exitcode '1': failure" ;;
*) begin; ended PASS; exit 0 ;;
esac
ended FAIL
exit 1
`

// A row that failed on an unavailable dependency alone runs again once, as
// Go reads the whole log, in the same invocation. Its rerun is the row's
// result: the run passes when it does, with both attempts in the log and in
// verdict.json and the rerun's job logs in a directory of their own. A row
// that failed on something else does not run again.
func TestLauncher_RerunsARowThatFailedOnAnUnavailableDependencyOnce(t *testing.T) {
	t.Parallel()

	classifier := buildTool(t, "preflight")

	const flags = "suite -test.paniconexit0 -test.count=1 -test.timeout=3h -test.v -test.run "

	row := func(name string) string { return "^TestTrial$/^" + name + "$" }

	for _, tc := range []struct {
		name   string
		rows   []string
		status int
		result string
		reruns []string
	}{
		{"the rerun passes", []string{"flaky", "one"}, 0, "Live result: passed: 1 row(s) on a rerun after an unavailable dependency; verdict.json has both attempts\n", []string{"flaky"}},
		{"only the unavailable row", []string{"defect", "flaky"}, 1, "Live result: failed\n", []string{"flaky"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rows := make([]string, 0, len(tc.rows))
			want := make([]string, 0, len(tc.rows)+1+len(tc.reruns))

			for _, name := range tc.rows {
				rows = append(rows, row(name))
				want = append(want, flags+row(name))
			}

			want = append(want, flags+"TestTrial -test.skip ^TestTrial$")
			for _, name := range tc.reruns {
				want = append(want, flags+row(name))
			}

			run := newRun(t, "FAKE_REAL_CLASSIFIER="+classifier, "FORGE_CI_LIVE_PREPARED="+preparedDir(t),
				"FAKE_FOCUSED_ROWS="+strings.Join(rows, "\n"), "FAKE_GO_SUITE="+fakeRerunSuite)
			run.repo = t.TempDir()
			run.checkout(t)

			stdout, stderr, status := run.exec(t, "focused", "TestTrial")
			if output := stdout + stderr; status != tc.status || !strings.Contains(output, tc.result) {
				t.Fatalf("status %d, want %d and %q\n%s", status, tc.status, tc.result, output)
			}

			calls := run.goCalls(t)
			if suites := slices.DeleteFunc(slices.Clone(calls), func(call string) bool { return !strings.HasPrefix(call, "suite ") }); !slices.Equal(suites, want) {
				t.Errorf("the suite ran as\n%s\nwant\n%s", strings.Join(suites, "\n"), strings.Join(want, "\n"))
			}

			logPath, log := run.logFile(t)

			// A rerun, and nothing else, keeps its job logs apart.
			jobLogs := filepath.Join(filepath.Dir(logPath), "job-logs")
			if got := strings.Count(strings.Join(calls, "\n")+"\n", "job-logs "+filepath.Join(jobLogs, "rerun")+"\n"); got != len(tc.reruns) {
				t.Errorf("%d processes kept their job logs in rerun/, want %d\n%s", got, len(tc.reruns), strings.Join(calls, "\n"))
			}

			if why := "\nLive cause: " + row("flaky") + ": infrastructure: name resolution (github.com); the row failed and runs again once\nFORGE_CI_LIVE_PACKAGE_BEGIN "; !strings.Contains(log, why) {
				t.Errorf("the log lacks %q:\n%s", why, log)
			}

			sum := sha256.Sum256([]byte(preparedEnv))
			if want := `forge_ci_live_prepared_env_sha256="` + hex.EncodeToString(sum[:]) + "\"\n"; !strings.Contains(log, want) {
				t.Errorf("the log's header does not record %q:\n%s", want, log)
			}

			verdict, err := os.ReadFile(filepath.Join(filepath.Dir(logPath), "verdict.json"))
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(string(verdict), `"reruns"`) || !strings.Contains(string(verdict), `"row": "`+row("flaky")+`"`) ||
				!strings.Contains(stdout, "Live verdict: "+filepath.Join(filepath.Dir(logPath), "verdict.json")+"\n") {
				t.Errorf("verdict.json:\n%s", verdict)
			}
		})
	}
}

// A pattern the row selection refuses is a usage error: nothing is built,
// no lock is taken and no evidence is written.
func TestLauncher_ARefusedPatternIsAUsageError(t *testing.T) {
	t.Parallel()

	run := newRun(t, "FORGE_CI_LIVE_PREPARED="+preparedDir(t), "FAKE_FOCUSED_ROWS_REFUSED=1")
	run.repo = t.TempDir()
	run.checkout(t)
	run.repo = t.TempDir()
	run.checkout(t)

	stdout, stderr, status := run.exec(t, "focused", "^TestTrial$/^no-such-lane$")
	if status != 2 || !strings.Contains(stderr, "selects no row") {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	requireNoEvidence(t, run)
}

// holdLock holds a live lock as another run would.
func holdLock(t *testing.T, run e2eRun) {
	t.Helper()

	lockDir := filepath.Join(run.stateHome, "forge-ci")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}

	held, err := os.OpenFile(filepath.Join(lockDir, "live.lock"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = held.Close() })

	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}

func TestLauncher_RefusesWhileAnotherRunHoldsTheLock(t *testing.T) {
	t.Parallel()
	run := newRun(t)
	holdLock(t, run)

	_, stderr, status := run.exec(t, "full")
	if status != 2 || !strings.Contains(stderr, "another live run holds") {
		t.Fatalf("status %d, stderr:\n%s", status, stderr)
	}

	if calls := run.goCalls(t); !slices.Equal(calls, admission) {
		t.Fatalf("expected only the preflight calls, got %v", calls)
	}

	requireNoEvidence(t, run)
}

// A full round that Forge Lab says the host has no room for stops before
// it takes a lock or builds anything, and keeps no evidence.
func TestLauncher_FullReleaseHeadroomRefusalStopsFirst(t *testing.T) {
	t.Parallel()
	run := newRun(t, "FAKE_HEADROOM_REFUSES=1")

	_, stderr, status := run.exec(t, "full")
	if status != 2 || !strings.Contains(stderr, "needs Forge Lab's full-release host check to pass") ||
		!strings.Contains(stderr, "FORGE_CI_LIVE_BLOCKED full-release-headroom") {
		t.Fatalf("status %d, stderr:\n%s", status, stderr)
	}

	if calls := run.goCalls(t); !slices.Equal(calls, admission[:4]) {
		t.Fatalf("expected to stop at the headroom check, got %v", calls)
	}

	requireNoEvidence(t, run)
}

// A preflight writes nothing to the lab, so it runs beside a run that holds
// the lock, and its log says it was a preflight.
func TestLauncher_PreflightRunsBesideAHeldLock(t *testing.T) {
	t.Parallel()
	run := newRun(t, "FORGE_CI_LIVE_PREFLIGHT=1")
	holdLock(t, run)

	stdout, stderr, status := run.exec(t, "full")
	if status != 0 || !strings.Contains(stdout, "live: preflight: each scenario stops at its admission") {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	if _, log := run.logFile(t); !strings.Contains(log, "\npreflight=1\n") {
		t.Fatalf("the log header does not mark the preflight:\n%s", log)
	}

	invalid := newRun(t, "FORGE_CI_LIVE_PREFLIGHT=yes")
	if _, stderr, status := invalid.exec(t, "full"); status != 2 || !strings.Contains(stderr, "FORGE_CI_LIVE_PREFLIGHT must be 1 or unset") {
		t.Fatalf("an invalid preflight setting ran: %d, %s", status, stderr)
	}
}

// A run that takes prepared images hands the prepared directory, its own
// commit and its working-tree state to the Go preflight, and builds and runs
// nothing when that refuses: the images are of one commit.
func TestLauncher_RunsNothingOnAPreparedDirectoryOfAnotherCommit(t *testing.T) {
	t.Parallel()
	dir := preparedDir(t)
	run := newRun(t, "FORGE_CI_LIVE_PREPARED="+dir, "FAKE_PREPARED_REFUSES=1", "FAKE_GO_TEST_OUTPUT="+fakeSuiteOutput)
	run.repo = t.TempDir()
	head := run.checkout(t)

	stdout, stderr, status := run.exec(t, "focused", "TestFake")
	if status != 2 {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	calls := run.goCalls(t)
	if want := "preflight prepared-source " + dir + " " + head + " ?? untracked"; !slices.Contains(calls, want) {
		t.Errorf("the preflight was not given %q:\n%s", want, strings.Join(calls, "\n"))
	}

	requireNothingBuilt(t, calls)
}

// A prepared run outside a git checkout is refused: a tree git cannot read
// is not a clean one.
func TestLauncher_RefusesAPreparedRunOutsideAGitCheckout(t *testing.T) {
	t.Parallel()
	run := newRun(t, "FORGE_CI_LIVE_PREPARED="+preparedDir(t))
	run.repo = t.TempDir()

	stdout, stderr, status := run.exec(t, "focused", "TestFake")
	if status != 2 || !strings.Contains(stderr, "FORGE_CI_LIVE_PREPARED needs the commit and the tree state of a git checkout") {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	calls := run.goCalls(t)
	if slices.ContainsFunc(calls, func(call string) bool { return strings.HasPrefix(call, "preflight prepared-source") }) {
		t.Errorf("the preflight checked a tree git could not read:\n%s", strings.Join(calls, "\n"))
	}

	requireNothingBuilt(t, calls)
}

func requireNothingBuilt(t *testing.T, calls []string) {
	t.Helper()

	if slices.ContainsFunc(calls, func(call string) bool {
		return strings.HasPrefix(call, "build") || strings.HasPrefix(call, "test") || strings.HasPrefix(call, "suite")
	}) {
		t.Errorf("the refused run built or ran something:\n%s", strings.Join(calls, "\n"))
	}
}

// checkout makes the run's repository a git checkout of one commit and an
// untracked file, with the run's environment, and returns the commit. A
// prepared run reads the git state of its repository, which is then this
// one and never the operator's; its scripts are this repository's.
func (run e2eRun) checkout(t *testing.T) string {
	t.Helper()

	if err := os.WriteFile(filepath.Join(run.repo, "tracked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(reporoot.Path(t), "scripts"), filepath.Join(run.repo, "scripts")); err != nil {
		t.Fatal(err)
	}

	var head string

	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "tracked", "scripts"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "test"},
		{"rev-parse", "--verify", "HEAD"},
	} {
		command := exec.CommandContext(t.Context(), "git", append([]string{"-C", run.repo}, args...)...)
		command.Env = run.env

		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}

		head = strings.TrimSpace(string(out))
	}

	if err := os.WriteFile(filepath.Join(run.repo, "untracked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	return head
}

// The command line is the script's: a usage error is 2 and says how.
func TestLauncher_UsageErrorsAre2(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{nil, {"full", "extra"}, {"focused"}, {"focused", ""}, {"--frobnicate"}, {"demo", "gitlab"}, {"consumer", "gitlab", "/abs"}} {
		var stdout, stderr strings.Builder

		if status := launch(append([]string{"--state=" + t.TempDir()}, args...), &stdout, &stderr); status != 2 || !strings.Contains(stderr.String(), "usage: ") {
			t.Errorf("%q: status %d\n%s", args, status, stderr.String())
		}
	}

	var stdout, stderr strings.Builder
	if status := launch([]string{"--state=" + t.TempDir(), "-h"}, &stdout, &stderr); status != 0 || !strings.Contains(stdout.String(), "FORGE_CI_LIVE_EVIDENCE_ROOT") {
		t.Errorf("help: status %d\n%s", status, stdout.String())
	}
}

// The suites keep full job logs beside the run's log, or where
// FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR says.
func TestLauncher_JobEvidenceDestination(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"default", "explicit"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			override := filepath.Join(t.TempDir(), "job-evidence")

			var env []string
			if name == "explicit" {
				env = []string{"FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR=" + override}
			}

			run := newRun(t, env...)

			out, errOut, status := run.exec(t, "focused", "SnapshotTrial")
			if status != 0 {
				t.Fatalf("status %d: %s\n%s", status, out, errOut)
			}

			log, _ := run.logFile(t)

			want := override
			if name == "default" {
				want = filepath.Join(filepath.Dir(log), "job-logs")
			}

			if got := run.goTestEnv(t)["FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR"]; got != want {
				t.Fatalf("suite evidence directory = %q, want %q", got, want)
			}
		})
	}
}

// The hosted GitHub trial's go runs offline whatever the caller's shell
// sets: the consumer trial, whose go takes the launcher's place, and the
// demo, which runs it as a child, alike.
func TestLauncher_HostedGitHubTrialRunsGoOffline(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the fake go reads its environment from /proc")
	}

	for name, args := range map[string][]string{
		"consumer": {"consumer", "github", "/absolute/consumer", "release", "org=1"},
		"demo":     {"demo", "github", "hello-go-cli", "checkout=" + t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := newRun(t, "GOTOOLCHAIN=auto", "GOPROXY=https://proxy.invalid", "GOSUMDB=sum.invalid")

			stdout, stderr, status := run.exec(t, args...)
			if status != 0 {
				t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
			}

			body, err := os.ReadFile(run.argvFile)
			if err != nil {
				t.Fatal(err)
			}

			got := slices.DeleteFunc(strings.Split(string(body), "\n"), func(line string) bool { return !strings.HasPrefix(line, "environ ") })
			slices.Sort(got)

			if want := []string{"environ GOPROXY=off", "environ GOSUMDB=off", "environ GOTOOLCHAIN=local"}; !slices.Equal(got, want) {
				t.Errorf("go was handed %q, want %q", got, want)
			}
		})
	}
}

// A package directory gone before its suite runs fails the run, and the
// log says why.
func TestLauncher_AMissingPackageDirectoryFailsInTheLog(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "gone")
	run := newRun(t, "FAKE_GO_PACKAGE="+missing)

	stdout, stderr, status := run.exec(t, "full")
	if status != 1 {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}

	if _, log := run.logFile(t); !strings.Contains(log, "live: cannot run the suite of "+missing+": ") {
		t.Errorf("the log does not say why the suite did not run:\n%s", log)
	}
}

// A go that cannot start ends the run as a shell would, 127, and says why.
func TestLauncher_SaysWhyACommandCouldNotStart(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "no-go")
	run := newRun(t, "GO="+missing)

	stdout, stderr, status := run.exec(t, "full")
	if status != 127 || !strings.Contains(stderr, "live: ") || !strings.Contains(stderr, missing) {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout, stderr)
	}
}

// The run removes its state directory when it ends, so a named one that
// holds more than the launcher is refused and kept: --state=. names the
// checkout. run-live-tests.sh's state, with the launcher in it, is
// covered by livetest's TestLiveLauncher_WaitsForCleanupAndReleasesLock.
func TestLauncher_RefusesAStateDirectoryItMayNotRemove(t *testing.T) {
	t.Parallel()

	full := t.TempDir()
	file := filepath.Join(full, "keep")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, state := range []string{full, file, filepath.Join(full, "missing")} {
		var stdout, stderr strings.Builder

		if status := launch([]string{"--state=" + state, "full"}, &stdout, &stderr); status != 2 || !strings.Contains(stderr.String(), "live: --state: ") {
			t.Errorf("%s: status %d\n%s", state, status, stderr.String())
		}
	}

	if _, err := os.Stat(file); err != nil {
		t.Errorf("the refused state directory lost its file: %v", err)
	}
}
