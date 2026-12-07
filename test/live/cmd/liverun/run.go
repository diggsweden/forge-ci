// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/diggsweden/forge-ci/internal/safeexec"
	"github.com/diggsweden/forge-ci/test/live/internal/livetest"
)

// retentionDays is how long the run directories stay under the log root:
// the live tier is human-invoked and has no CI artifact to retrieve.
const retentionDays = 5

// The go command's flags for the live tier's build tag and for a build
// without version control stamping.
const (
	liveTag    = "-tags=live"
	noVCSStamp = "-buildvcs=false"
)

// offlineGo keeps a go command to this toolchain and the module cache: it
// fetches no toolchain, module or checksum.
var offlineGo = []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off"}

// testPackages are the packages whose compiled tests the run runs.
var testPackages = []string{"./test/live/internal/livetest/...", "./test/live/conformance", "./test/live/githubconsumer"}

// launcher runs the live tier from repo, building into state.
type launcher struct {
	repo, state, goBin string
	stdout, stderr     io.Writer
	sv                 *supervisor
}

// failure ends the launcher with status. Its message, when it has one, is
// what the launcher says; else the step has said why.
type failure struct {
	status  int
	message string
}

func (f failure) Error() string {
	if f.message != "" {
		return f.message
	}

	return "exit status " + strconv.Itoa(f.status)
}

// ended says why err ends the launcher, unless said, and returns the exit
// status: a failure's, else 1.
func (l *launcher) ended(err error) int {
	if f, ok := errors.AsType[failure](err); ok {
		if f.message != "" {
			_, _ = fmt.Fprintln(l.stderr, f.message)
		}

		return f.status
	}

	_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

	return 1
}

// command is a command of the launcher's, in the repository, with the
// launcher's environment and streams; extra settings override it.
func (l *launcher) command(name string, args []string, extra ...string) *exec.Cmd {
	// No context: the supervisor, not a cancellation, ends what it runs.
	command := exec.Command(name, args...) //nolint:gosec,noctx // G204,G702: go, git, bash or a tool the run built.
	command.Dir = l.repo
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, l.stdout, l.stderr

	if len(extra) > 0 {
		command.Env = withEnv(os.Environ(), extra...)
	}

	return command
}

// withEnv is env with settings, a name's earlier entries dropped: exec.Cmd
// keeps a name's last entry, but syscall.Exec hands on every entry, and a
// Go program reads the first.
func withEnv(env []string, settings ...string) []string {
	names := make([]string, 0, len(settings))
	for _, setting := range settings {
		name, _, _ := strings.Cut(setting, "=")
		names = append(names, name)
	}

	return append(safeexec.EnvWithout(env, names...), settings...)
}

// run runs a command in the foreground. A command that ran has said why it
// failed; one that could not start has not, so its failure says why.
func (l *launcher) run(command *exec.Cmd) error {
	err := l.sv.foreground(command)
	if err == nil {
		return nil
	}

	if _, ran := errors.AsType[*exec.ExitError](err); ran {
		return failure{status: exitStatus(err)}
	}

	return failure{status: exitStatus(err), message: "live: " + err.Error()}
}

// output runs a command in the foreground and returns its standard output
// without its trailing newlines, as a shell's command substitution does.
func (l *launcher) output(command *exec.Cmd) (string, error) {
	var out bytes.Buffer

	command.Stdout = &out
	err := l.run(command)

	return strings.TrimRight(out.String(), "\n"), err
}

// preflight runs a mode of the live tools' Go command, built for the run.
func (l *launcher) preflight(args []string, extra ...string) *exec.Cmd {
	return l.command(filepath.Join(l.state, "preflight"), args, extra...)
}

// live runs the live tier's profile, focused on scenario, and returns its
// exit status.
func (l *launcher) live(profile, scenario string) int {
	status, err := l.liveRun(profile, scenario)
	if err != nil {
		return l.ended(err)
	}

	return status
}

func (l *launcher) liveRun(profile, scenario string) (int, error) {
	if err := os.Setenv("FORGE_CI_LIVE_PROFILE", profile); err != nil {
		return 0, err
	}

	// FORGE_CI_LIVE_PREFLIGHT=1 makes the run a preflight: each scenario
	// runs its admission, every check it makes before an effect, and stops
	// there at livetest.Admitted; one without that boundary is skipped at
	// its first lab effect, before it. It writes nothing to the lab.
	preflight := os.Getenv("FORGE_CI_LIVE_PREFLIGHT")
	if preflight != "" && preflight != "1" {
		return 0, failure{status: 2, message: "live: FORGE_CI_LIVE_PREFLIGHT must be 1 or unset"}
	}

	// The live tools' Go command is built once for the run: every check,
	// plan and classification below runs this binary in the repository.
	if err := l.run(l.command(l.goBin, goBuild(noVCSStamp, "-o", filepath.Join(l.state, "preflight"), "./test/live/internal/livetest/preflight"))); err != nil {
		return 0, err
	}

	run, err := l.admit(profile, scenario)
	if err != nil {
		return 0, err
	}

	run.profile, run.scenario, run.preflight = profile, scenario, preflight != ""

	locks, err := l.lock(run)
	if err != nil {
		return 0, err
	}

	defer func() {
		for _, lock := range locks {
			_ = lock.Close()
		}
	}()

	if err := l.newRunDir(run); err != nil {
		return 0, err
	}

	if err := l.build(run); err != nil {
		return 0, err
	}

	return l.suites(run)
}

// runFacts is what one run has learned before its suite runs.
type runFacts struct {
	profile, scenario       string
	preflight               bool
	testTimeout, report     string
	selection               selection
	providerScope, endpoint string
	account                 string
	logPath, runDir         string
	startedAt, sourceCommit string
	packages                []string
}

// admit preflights the run before anything is built: the watchdog, the
// contract, a prepared directory, the rows a pattern selects, the host
// tools, the disk and the run's scope.
func (l *launcher) admit(profile, scenario string) (*runFacts, error) {
	run := &runFacts{selection: selection{others: scenario}}

	var err error
	if run.testTimeout, err = l.output(l.preflight([]string{"test-timeout"})); err != nil {
		return nil, err
	}

	if err := os.Setenv("FORGE_CI_LIVE_TEST_TIMEOUT", run.testTimeout); err != nil {
		return nil, err
	}

	// It locates the contract for this suite's lab account and validates it
	// exactly as the scenarios will. A refusal says where it looked; an
	// accepted contract is explained, run identity included, so the operator
	// sees what the run will touch. The report is kept for the log header.
	if run.report, err = l.output(l.preflight(nil)); err != nil {
		return nil, err
	}

	_, _ = fmt.Fprintln(l.stdout, run.report)

	if err := l.admitPrepared(); err != nil {
		return nil, err
	}

	if profile == "focused" && os.Getenv("FORGE_CI_LIVE_PREPARED") != "" && os.Getenv("FORGE_CI_LIVE_CONSUMER") == "" {
		if run.selection, err = l.focusedSelection(scenario); err != nil {
			return nil, err
		}
	}

	run.selection.scenario = scenario

	// The pinned host tools the scenarios run must resolve to real
	// executables, not to a mise shim with nothing installed behind it.
	tools := l.preflight([]string{"host-tools"})
	tools.Stdout = io.Discard

	if err := l.run(tools); err != nil {
		return nil, err
	}

	// A full round can write tens of GiB. Forge Lab owns the floor and which
	// filesystems the road's jobs write to, so Go asks it, before anything
	// is built.
	if err := l.run(l.preflight([]string{"full-release-headroom"})); err != nil {
		_, _ = fmt.Fprintln(l.stderr, "FORGE_CI_LIVE_BLOCKED full-release-headroom")

		return nil, failure{status: 2}
	}

	scope, err := l.output(l.preflight([]string{"run-scope"}))
	if err != nil {
		return nil, failure{status: 2}
	}

	fields := strings.Fields(scope)
	fields = append(fields, "", "", "")
	run.providerScope, run.endpoint, run.account = fields[0], fields[1], strings.Join(strings.Fields(strings.Join(fields[2:], " ")), " ")

	return run, nil
}

// admitPrepared checks a prepared directory against this tree. Prepared
// images are of one commit; a run that takes them tests that commit and
// nothing on top of it. The header records the hash of the prepared.env
// it took, never its values, so the delta runs of one prepared directory
// can be told apart from others.
func (l *launcher) admitPrepared() error {
	if err := os.Unsetenv("FORGE_CI_LIVE_PREPARED_ENV_SHA256"); err != nil {
		return err
	}

	prepared := os.Getenv("FORGE_CI_LIVE_PREPARED")
	if prepared == "" {
		return nil
	}

	// A tree git cannot read is not taken for a clean one.
	head, err := l.output(l.command("git", []string{"-C", l.repo, "rev-parse", "--verify", "HEAD"}))
	if err != nil {
		return errUnreadableTree
	}

	tree, err := l.output(l.command("git", []string{"-C", l.repo, "status", "--porcelain", "--untracked-files=all"}))
	if err != nil {
		return errUnreadableTree
	}

	if err := l.run(l.preflight([]string{"prepared-source", prepared, head, tree})); err != nil {
		return err
	}

	env, err := os.ReadFile(filepath.Join(prepared, "prepared.env")) //nolint:gosec // The operator's prepared directory.
	if err != nil {
		return err
	}

	sum := sha256.Sum256(env)

	return os.Setenv("FORGE_CI_LIVE_PREPARED_ENV_SHA256", hex.EncodeToString(sum[:]))
}

// errUnreadableTree refuses a prepared run whose commit or tree git could
// not say.
var errUnreadableTree = failure{status: 2, message: "live: FORGE_CI_LIVE_PREPARED needs the commit and the tree state of a git checkout"}

// focusedSelection asks Go what a pattern of a prepared run selects. A
// pattern normally selects a lane: many rows of the Go tables, which run
// one after another inside one test and take hours together. Go owns the
// tables and says which rows the pattern selects, each as the pattern that
// runs that row alone; the suite runs a process for each. A pattern Go
// refuses is a usage error.
//
// A run set below the full one (FORGE_CI_LIVE_SET) has fewer rows. The rows
// of the full set still say which tests are the tables', so a test whose
// rows are all outside the set is not run whole with everything else, and
// Go says what else the set runs (others): the scenarios the pattern names
// exactly, and in the medium set the lanes' scenarios. Empty, nothing else
// runs. A delta run (FORGE_CI_LIVE_AFTER) has the rows and scenarios of its
// set that the set after did not run; of the full set, Go says which
// scenarios to skip.
//
// A row whose runner pool the endpoint does not publish is left out: Go
// prints a FORGE_CI_LIVE_LEFT_OUT line for each after the rows, saying why;
// the run's log records each, and the row neither runs nor fails.
func (l *launcher) focusedSelection(scenario string) (selection, error) {
	sel := selection{others: scenario}

	ask := func(args []string, extra ...string) (string, error) {
		out, err := l.output(l.preflight(args, extra...))
		if err != nil {
			return "", failure{status: 2}
		}

		return out, nil
	}

	focused, err := ask([]string{"focused-rows", scenario})
	if err != nil {
		return sel, err
	}

	sel.rows, sel.leftOut = readFocusedRows(focused)
	for _, line := range sel.leftOut {
		_, _ = fmt.Fprintln(l.stdout, line)
	}

	sel.tableRows, sel.tableLeftOut = sel.rows, sel.leftOut

	if set := os.Getenv("FORGE_CI_LIVE_SET"); (set != "" && set != "full") || os.Getenv("FORGE_CI_LIVE_AFTER") != "" {
		if focused, err = ask([]string{"focused-rows", scenario}, "FORGE_CI_LIVE_SET=full", "FORGE_CI_LIVE_AFTER="); err != nil {
			return sel, err
		}

		sel.tableRows, sel.tableLeftOut = readFocusedRows(focused)

		if sel.others, err = ask([]string{"focused-scenarios", scenario}); err != nil {
			return sel, err
		}

		if sel.skipped, err = ask([]string{"focused-skip", scenario}); err != nil {
			return sel, err
		}
	}

	return sel, nil
}

// readFocusedRows splits a focused-rows output into its row patterns and
// its left-out lines.
func readFocusedRows(output string) ([]string, []string) {
	var rows, leftOut []string

	for line := range strings.SplitSeq(output, "\n") {
		switch {
		case line == "":
		case strings.HasPrefix(line, "FORGE_CI_LIVE_LEFT_OUT "):
			leftOut = append(leftOut, line)
		default:
			rows = append(rows, line)
		}
	}

	return rows, leftOut
}

// lockName is what a lab account's lock may be named by.
var lockName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// lock takes the run's live locks. A run of both forges owns live.lock
// exclusively. A run of one endpoint takes it shared and the lock of its
// lab account on that endpoint exclusively: a run's scratch repositories and
// packages all sit under its account, so independent endpoints may overlap,
// and so may runs on one endpoint under different accounts, while two runs
// on one account cannot. Locks stay at fixed state paths and are never
// unlinked; this process alone holds them, through the suite's cleanup,
// and no child inherits them. A preflight writes nothing to the lab, so it
// takes no lock and may run beside another run.
func (l *launcher) lock(run *runFacts) ([]*os.File, error) {
	if run.preflight {
		_, _ = fmt.Fprintln(l.stdout, "live: preflight: each scenario stops at its admission; nothing is written to the lab")

		return nil, nil
	}

	state, err := stateHome()
	if err != nil {
		return nil, err
	}

	dir := filepath.Join(state, "forge-ci")
	if err := makePrivateDir(dir); err != nil {
		return nil, err
	}

	return takeLocks(dir, run.providerScope, run.endpoint, run.account, l.stderr)
}

// takeLocks takes the locks of a run of scope in dir, or says which one
// another run holds and fails with status 2.
func takeLocks(dir, scope, endpoint, account string, stderr io.Writer) ([]*os.File, error) {
	live := filepath.Join(dir, "live.lock")

	shared := scope != "all"

	lock, held, err := flock(live, shared)
	if err != nil {
		return nil, err
	}

	if held {
		_, _ = fmt.Fprintf(stderr, "live: another live run holds %s; wait for it to finish\n", live)

		return nil, failure{status: 2}
	}

	if !shared {
		return []*os.File{lock}, nil
	}

	if !lockName.MatchString(endpoint + "-" + account) {
		_ = lock.Close()

		_, _ = fmt.Fprintf(stderr, "live: the %s lab account %q cannot name a lock\n", endpoint, account)

		return nil, failure{status: 2}
	}

	accountLock := filepath.Join(dir, "live-"+endpoint+"-"+account+".lock")

	own, held, err := flock(accountLock, false)
	if err != nil {
		_ = lock.Close()

		return nil, err
	}

	if held {
		_ = lock.Close()

		_, _ = fmt.Fprintf(stderr, "live: another %s live run as %s holds %s; wait for it to finish, or run as another lab account\n", endpoint, account, accountLock)

		return nil, failure{status: 2}
	}

	return []*os.File{lock, own}, nil
}

// stateHome is XDG_STATE_HOME, else ~/.local/state. One that is not
// absolute is refused: the locks would land in the working directory.
func stateHome() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if home := os.Getenv("HOME"); dir == "" && home != "" {
		dir = filepath.Join(home, ".local/state")
	}

	if !filepath.IsAbs(dir) {
		return "", failure{status: 2, message: "live: the live locks need an absolute XDG_STATE_HOME or HOME"}
	}

	return dir, nil
}

// makePrivateDir makes dir and its parents and leaves dir private.
func makePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	return os.Chmod(dir, 0o700) //nolint:gosec // G302,G703: a directory needs its search bit; the live tier's own directory.
}

// newRunDir makes the run's directory, as livetest.LiveRunDir names it, and
// prunes the old ones beside it.
func (l *launcher) newRunDir(run *runFacts) error {
	dir, err := livetest.LiveRunDir(os.Getenv, time.Now())
	if err != nil {
		return failure{status: 2, message: "live: " + err.Error()}
	}

	if err := pruneRunDirs(filepath.Dir(dir), time.Now()); err != nil {
		return err
	}

	run.runDir = dir
	run.logPath = filepath.Join(run.runDir, "live-run.log")

	// Full redacted job logs must survive scratch-repository cleanup too.
	// Honor the evidence override before the durable default.
	if os.Getenv("FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR") == "" {
		return os.Setenv("FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR", filepath.Join(run.runDir, "job-logs"))
	}

	return nil
}

// pruneRunDirs removes the run directories under root older than the
// retention: a directory named as a run's whose age in whole days is more
// than retentionDays, as find's -mtime +retentionDays.
func pruneRunDirs(root string, now time.Time) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if matched, _ := filepath.Match("20??????T??????Z-*", entry.Name()); !matched || !entry.IsDir() {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		if now.Sub(info.ModTime())/(24*time.Hour) > retentionDays {
			if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
				return err
			}
		}
	}

	return nil
}

// goBuild is the arguments of a go build of flags.
func goBuild(flags ...string) []string {
	return append([]string{"build"}, flags...)
}

// build builds the product and the runner-side helpers for the lab's runner
// architecture, as the contract states it, and compiles the suites. The
// product is built here, outside the tests, and handed over by path: a
// suite that compiles its own binary proves something about the source it
// happened to see, not about the artifact the release flow produces.
func (l *launcher) build(run *runFacts) error {
	arch, err := l.output(l.preflight([]string{"runner-arch"}))
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(l.stdout, "live: building runner binaries for linux/%s, the lab runners architecture\n", arch)

	if err := l.buildBinaries(arch); err != nil {
		return err
	}

	if err := l.compileSuites(run); err != nil {
		return err
	}

	return l.exportBinaries()
}

// stateFile is the path of name in the run's state directory.
func (l *launcher) stateFile(name string) string {
	return filepath.Join(l.state, name)
}

// buildBinaries builds the product for the host and for the runners of
// arch, the runner-side helpers and the Forgejo layer's binary, and checks
// that the host's build runs.
func (l *launcher) buildBinaries(arch string) error {
	at := l.stateFile
	runner := []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + arch}
	// trimmed is a reproducible build of flags: no local paths, no version
	// control stamp.
	trimmed := func(flags ...string) []string {
		return goBuild(append([]string{"-trimpath", noVCSStamp}, flags...)...)
	}

	for _, step := range []struct {
		args []string
		env  []string
	}{
		{trimmed("-o", at("forge-ci-host"), "./cmd/forge-ci"), []string{"CGO_ENABLED=0"}},
		{trimmed("-o", at("forge-ci-runner"), "./cmd/forge-ci"), runner},
		{trimmed("-o", at("credential-proxy"), "./test/live/internal/livetest/credentialproxy"), runner},
		{trimmed("-o", at("probe-json"), "./test/live/internal/livetest/probejson"), runner},
		{trimmed("-ldflags=-s -w", "-o", at("cargo-cache-probe"), "./test/live/internal/livetest/cargocacheprobe"), runner},
	} {
		if err := l.run(l.command(l.goBin, step.args, step.env...)); err != nil {
			return err
		}
	}

	// The Forgejo layer's binary, as its jobs download it: the build of the
	// runners' architecture that the tree's checksum names, which the layer
	// scenarios publish to the lab.
	if err := l.run(l.command("bash", []string{"scripts/ci/engine-binary.sh", "build", arch, at("forge-ci-layer")})); err != nil {
		return err
	}

	for _, name := range []string{"forge-ci-host", "forge-ci-runner", "credential-proxy", "probe-json"} {
		if err := os.Chmod(at(name), 0o500); err != nil { //nolint:gosec // G302: an executable the run built, owner-only.
			return err
		}
	}

	version := l.command(at("forge-ci-host"), []string{"--version"})
	version.Stdout = io.Discard

	return l.run(version)
}

// compileSuites compiles the suites into the state directory and records
// the packages that have tests.
func (l *launcher) compileSuites(run *runFacts) error {
	// Run the compiled suites directly: the go test driver's signal handling
	// can terminate a test before its cancellation-aware cleanup runs.
	if err := makePrivateDir(l.stateFile("tests")); err != nil {
		return err
	}

	if err := l.run(l.command(l.goBin, append([]string{"test", "-c", liveTag, noVCSStamp, "-o", l.stateFile("tests") + "/"}, testPackages...))); err != nil {
		return err
	}

	packages, err := l.output(l.command(l.goBin, append([]string{"list", liveTag, "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}"}, testPackages...)))
	if err != nil {
		return err
	}

	for line := range strings.SplitSeq(packages, "\n") {
		if line != "" {
			run.packages = append(run.packages, line)
		}
	}

	return nil
}

// exportBinaries hands the built binaries to the suites by path.
func (l *launcher) exportBinaries() error {
	at := l.stateFile

	runnerBinary, err := os.ReadFile(at("forge-ci-runner"))
	if err != nil {
		return err
	}

	sum := sha256.Sum256(runnerBinary)

	for name, value := range map[string]string{
		"FORGE_CI_LIVE_BIN":                   at("forge-ci-host"),
		"FORGE_CI_LIVE_RUNNER_BIN":            at("forge-ci-runner"),
		"FORGE_CI_LIVE_RUNNER_SHA256":         hex.EncodeToString(sum[:]),
		"FORGE_CI_LIVE_CREDENTIAL_PROXY_BIN":  at("credential-proxy"),
		"FORGE_CI_LIVE_PROBE_JSON_BIN":        at("probe-json"),
		"FORGE_CI_LIVE_CARGO_CACHE_PROBE_BIN": at("cargo-cache-probe"),
		"FORGE_CI_LIVE_LAYER_BIN":             at("forge-ci-layer"),
	} {
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}

	return nil
}

// header is the head of the run's log: when and what ran, the inputs a
// consumer recipe was given, so the run can be repeated from its log, the
// preflight report and the rows left out.
func header(run *runFacts, getenv func(string) string) string {
	var out strings.Builder

	fmt.Fprintf(&out, "started_at=%s\nsource_commit=%s\nprofile=%s\nprovider=%s\nendpoints=%s\nscenario=%q\n",
		run.startedAt, run.sourceCommit, run.profile, run.providerScope, getenv("LAB_ENDPOINTS"), run.scenario)

	if run.preflight {
		out.WriteString("preflight=1\n")
	}

	// A setting names a variable or a secret and never carries a secret. An
	// external registry's token stays in its file; its path and user are
	// logged. verdict.json records the same inputs (livetest.LiveRunInputs).
	for _, input := range livetest.LiveRunInputs {
		if value := getenv(input); value != "" {
			fmt.Fprintf(&out, "%s=%q\n", strings.ToLower(input), value)
		}
	}

	out.WriteString(run.report + "\n")

	for _, line := range run.selection.leftOut {
		out.WriteString(line + "\n")
	}

	return out.String()
}

// suites writes the log's header, runs the suites under the log and
// classifies the run.
func (l *launcher) suites(run *runFacts) (int, error) {
	run.startedAt = time.Now().UTC().Format("2006-01-02T15:04:05Z")

	commit := l.command("git", []string{"-C", l.repo, "rev-parse", "--verify", "HEAD"})
	commit.Stderr = io.Discard

	var err error
	if run.sourceCommit, err = l.output(commit); err != nil {
		run.sourceCommit = "unavailable"
	}

	if err := os.WriteFile(run.logPath, []byte(header(run, os.Getenv)), 0o600); err != nil {
		return 0, err
	}

	log, err := openLog(run.logPath, l.stdout)
	if err != nil {
		return 0, err
	}

	l.sv.trap()

	suites := &suiteRun{
		sel:         run.selection,
		preflight:   run.preflight,
		log:         log,
		interrupted: l.sv.isInterrupted,
		now:         time.Now,
		list:        l.listTests,
		exec:        func(pkg string, rerun bool, args []string) int { return l.execSuite(run, log, pkg, rerun, args) },
	}

	suites.first(run.packages)

	if suites.wantsReruns() {
		loggerStatus := log.close()

		rerunRows, err := l.output(l.preflight([]string{"rerun-rows", run.logPath}))
		if err != nil {
			rerunRows = ""
		}

		if log, err = openLog(run.logPath, l.stdout); err != nil {
			return 0, err
		}

		log.status = loggerStatus
		suites.log = log
		suites.reruns(rerunRows)
	}

	status := suites.status()

	if loggerStatus := log.close(); loggerStatus != 0 && status == 0 {
		status = loggerStatus
	}

	interrupted := suites.isInterrupted()
	if interrupted {
		status = 130
	}

	// Result interpretation belongs to the Go test harness, including
	// all-skipped trees, lab failures and log-read failures. The classifier
	// also writes verdict.json beside the log, read from the redacted log and
	// given the run's header as values.
	classification, err := l.output(l.preflight([]string{"classify-run", strconv.Itoa(status), run.logPath},
		"FORGE_CI_LIVE_RUN_STARTED_AT="+run.startedAt, "FORGE_CI_LIVE_RUN_SOURCE_COMMIT="+run.sourceCommit,
		"FORGE_CI_LIVE_RUN_PROVIDER="+run.providerScope, "FORGE_CI_LIVE_RUN_SCENARIO="+run.scenario))
	if err != nil {
		classification = "1 failed"
	}

	status, verdict := readClassification(classification)
	if interrupted {
		status, verdict = 130, "interrupted"
	}

	_, _ = fmt.Fprintf(l.stdout, "Live result: %s\n", verdict)
	_, _ = fmt.Fprintf(l.stdout, "Live log: %s (retained for %d days)\n", run.logPath, retentionDays)

	if info, err := os.Stat(filepath.Join(run.runDir, "verdict.json")); err == nil && info.Mode().IsRegular() {
		_, _ = fmt.Fprintf(l.stdout, "Live verdict: %s\n", filepath.Join(run.runDir, "verdict.json"))
	}

	return status, nil
}

// readClassification reads the classifier's first line: the exit status,
// then the verdict.
func readClassification(line string) (int, string) {
	line, _, _ = strings.Cut(line, "\n")
	word, verdict, _ := strings.Cut(strings.TrimLeft(line, " \t"), " ")

	status, err := strconv.Atoi(word)
	if err != nil {
		status = 1
	}

	return status, strings.Trim(verdict, " \t")
}

// listTests lists the tests of a package's compiled suite that pattern
// matches.
func (l *launcher) listTests(pkg, pattern string) string {
	command := l.command(l.suiteBinary(pkg), []string{"-test.list", pattern})
	command.Dir = pkg

	out, _ := l.output(command)

	return out
}

func (l *launcher) suiteBinary(pkg string) string {
	return filepath.Join(l.state, "tests", filepath.Base(pkg)+".test")
}

// execSuite runs a package's compiled suite once, in the package's
// directory, its output to the log, and returns its status. A rerun keeps
// its job logs in rerun/ under the run's.
func (l *launcher) execSuite(run *runFacts, log *runLog, pkg string, rerun bool, args []string) int {
	if _, err := os.Stat(pkg); err != nil {
		_, _ = fmt.Fprintf(log, "live: cannot run the suite of %s: %v\n", pkg, err)

		return 1
	}

	flags := append([]string{"-test.paniconexit0", "-test.count=1", "-test.timeout=" + run.testTimeout, "-test.v"}, args...)

	command := exec.Command(l.suiteBinary(pkg), flags...) //nolint:gosec,noctx // G204,G702: the suite the run compiled; the supervisor ends it.
	command.Dir = pkg
	command.Stdout, command.Stderr = log.pipe, log.pipe

	if rerun {
		command.Env = withEnv(os.Environ(), "FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR="+os.Getenv("FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR")+"/rerun")
	}

	return l.sv.runSuite(command)
}
