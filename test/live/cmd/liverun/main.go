// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Command liverun is the live tier's launcher, which scripts/ci/run-live-tests.sh
// builds and runs: it preflights the lab contract and host tools, builds
// the product, runs the suite under the live locks and keeps a
// credential-redacted log. Its demo and consumer modes are `just demo` and
// `just test-live-consumer`: they turn a recipe's words into the scenario
// inputs and run that scenario. It is a developer tool, never shipped.
//
//	liverun [--repo=<dir>] [--state=<dir>] full
//	liverun [--repo=<dir>] [--state=<dir>] focused <go-test-run-filter>
//	liverun [--repo=<dir>] [--state=<dir>] demo <forge> <name> [setting...]
//	liverun [--repo=<dir>] [--state=<dir>] consumer <forge> <checkout> <event> [setting...]
//
// The repository defaults to the working directory. The state directory, a
// private scratch directory for the run's builds, is removed when the
// command ends; it defaults to a new one under TMPDIR, and one named must
// hold nothing but the launcher.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

// errStateHoldsMore refuses a --state directory the run may not remove.
var errStateHoldsMore = errors.New("holds more than the launcher; the run removes it when it ends")

func main() {
	syscall.Umask(0o077)
	os.Exit(launch(os.Args[1:], os.Stdout, os.Stderr))
}

// usageText is the command line the launcher takes, as run-live-tests.sh.
const usageText = "usage: scripts/ci/run-live-tests.sh full\n" +
	"       scripts/ci/run-live-tests.sh focused <go-test-run-filter>\n" +
	"       scripts/ci/run-live-tests.sh demo <forge> <name> [setting...]\n" +
	"       scripts/ci/run-live-tests.sh consumer <forge> <checkout> <event> [setting...]\n"

// launch runs one command line and returns the exit status.
func launch(args []string, stdout, stderr io.Writer) int {
	repo, state, args := splitOptions(args)

	var err error
	if repo == "" {
		if repo, err = os.Getwd(); err != nil {
			_, _ = fmt.Fprintf(stderr, "live: %v\n", err)

			return 2
		}
	}

	if state == "" {
		if state, err = os.MkdirTemp("", "forge-ci-live."); err != nil {
			_, _ = fmt.Fprintf(stderr, "live: %v\n", err)

			return 2
		}
	} else if err = scratchDir(state); err != nil {
		_, _ = fmt.Fprintf(stderr, "live: --state: %v\n", err)

		return 2
	}

	sv := newSupervisor(func() { _ = os.RemoveAll(state) }) //nolint:gosec // G703: scratchDir or MkdirTemp made it the run's own.
	defer sv.stop()
	defer sv.cleanup()

	ln := &launcher{repo: repo, state: state, goBin: goCommand(), stdout: stdout, stderr: stderr, sv: sv}

	return ln.dispatch(args)
}

// scratchDir refuses a --state the run may not remove when it ends: one
// that is not a directory holding nothing but this launcher, as
// run-live-tests.sh builds it into a fresh mktemp -d.
func scratchDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}

	selfInfo, err := os.Stat(self)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if info, err := entry.Info(); err != nil || !os.SameFile(info, selfInfo) {
			return fmt.Errorf("%s %w", dir, errStateHoldsMore)
		}
	}

	return nil
}

// splitOptions takes the leading --repo= and --state= options off args.
func splitOptions(args []string) (string, string, []string) {
	repo, state := "", ""

	for len(args) > 0 {
		if value, ok := strings.CutPrefix(args[0], "--repo="); ok {
			repo = value
		} else if value, ok := strings.CutPrefix(args[0], "--state="); ok {
			state = value
		} else {
			break
		}

		args = args[1:]
	}

	return repo, state, args
}

// dispatch runs the command the words after the options name.
func (l *launcher) dispatch(args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(l.stderr, usageText)

		return 2
	}

	switch args[0] {
	case "-h", "--help":
		_, _ = fmt.Fprint(l.stdout, usageText+helpText)

		return 0
	case "full":
		if len(args) != 1 {
			break
		}

		return l.live("full", "")
	case "focused":
		if len(args) != 2 || args[1] == "" {
			break
		}

		return l.live("focused", args[1])
	case "demo":
		if len(args) < 3 {
			break
		}

		return l.demo(args[1], args[2], args[3:])
	case "consumer":
		if len(args) < 4 {
			break
		}

		return l.consumer(args[1], args[2], args[3], args[4:])
	default:
		if strings.HasPrefix(args[0], "-") {
			_, _ = fmt.Fprintf(l.stderr, "live: unknown option: %s\n", args[0])
		}
	}

	_, _ = fmt.Fprint(l.stderr, usageText)

	return 2
}

// goCommand is the go command the launcher builds with: GO, else go.
func goCommand() string {
	if goBin := os.Getenv("GO"); goBin != "" {
		return goBin
	}

	return "go"
}

const helpText = `
Runs the live-forge conformance tier against the Forge Lab: preflight the lab
contract and host tools, build the product, run the suite, keep a
credential-redacted log. demo and consumer are just demo and
just test-live-consumer, which document their settings.

Profiles:
  full     every live scenario in the provider scope
  focused  only the scenarios <go-test-run-filter> matches (go test -run)

A table row of a prepared run that failed on a host its jobs could not reach,
and on nothing else, runs again once, after the run's other rows;
verdict.json has both attempts. docs/live-runs.md has the rule.

Environment:
  LAB_ENDPOINTS           the endpoints to drive, by name, comma-separated:
                          forgejo, arbinel or gitlab, at most one of a kind
                          (default: the contract's forgejo and gitlab)
  FORGE_CI_LIVE_SET       full (default), medium or small: the table rows
                          of a prepared run, and the visibility of each,
                          that the run set has (docs/live-runs.md)
  FORGE_CI_LIVE_AFTER     small or medium, a set below FORGE_CI_LIVE_SET:
                          a delta run, of what FORGE_CI_LIVE_SET runs and
                          this set did not (docs/live-runs.md, Run sets)
  GO                      the go command (default: go)
  LAB_TARGETS_FILE        the lab contract (default:
                          $XDG_STATE_HOME/forge-lab/targets/forgeci.json)
  FORGE_CI_LIVE_EVIDENCE_ROOT
                          absolute directory for the run logs, kept 5 days
                          (default: $XDG_STATE_HOME/forge-ci/live-runs)
  FORGE_CI_LIVE_TEST_TIMEOUT
                           bounded process watchdog; defaults to 3h, or 8h
                           for an explicit two-release trial; at most 12h
  FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR
                          full job logs (default: <run directory>/job-logs);
                          a row's rerun keeps its own in rerun/ under it
  XDG_STATE_HOME          state root (default: ~/.local/state); the live
                          locks are forge-ci/live*.lock under it
  TMPDIR                  where the product and the live tools are built
                          for the run
  FORGE_CI_LIVE_DEMO, FORGE_CI_LIVE_CONSUMER*, FORGE_CI_LIVE_ADMIN_*,
  FORGE_CI_LIVE_EXTERNAL_REGISTRY_*, FORGE_CI_LIVE_*_IMAGE_BUILDER,
  FORGE_CI_LIVE_IMAGE_PLAN_JOB_IMAGE
  FORGE_CI_LIVE_IMAGE_PLAN_PUBLISH_IMAGE FORGE_CI_LIVE_IMAGE_PLAN_RUNNER_LABEL
  FORGE_CI_LIVE_IMAGE_PLAN_TRIVY_{VULN_DB,JAVA_DB,CACHE_DIR,MAX_AGE}
                          scenario inputs; those set are recorded in the log
`
