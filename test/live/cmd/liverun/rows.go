// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// selection is what a run's pattern selects, as Go said it.
type selection struct {
	// scenario is the run's pattern, empty for the full profile.
	scenario string
	// rows are the patterns of the table rows the run set runs, each in a
	// process of its own, and leftOut the FORGE_CI_LIVE_LEFT_OUT lines of
	// those the run leaves out.
	rows, leftOut []string
	// tableRows and tableLeftOut are the same of the full set, which say
	// which tests are the tables'.
	tableRows, tableLeftOut []string
	// others is the pattern of what runs beside the rows, empty for
	// nothing; skipped what a delta run of the full set leaves out of it.
	others, skipped string
}

// rowTests is the tests whose rows run a process each, as one pattern: the
// binary that has such a test runs its rows, and the run of everything
// else the pattern selects leaves these tests out, a test whose rows are
// all left out too.
func (sel selection) rowTests() string {
	var tests []string

	for _, row := range sel.tableRows {
		if test, _, _ := strings.Cut(row, "/"); !slices.Contains(tests, test) {
			tests = append(tests, test)
		}
	}

	for _, line := range sel.tableLeftOut {
		row := strings.TrimPrefix(line, "FORGE_CI_LIVE_LEFT_OUT ")
		if test, _, _ := strings.Cut(row, "/"); !slices.Contains(tests, "^"+test+"$") {
			tests = append(tests, "^"+test+"$")
		}
	}

	return strings.Join(tests, "|")
}

// suiteRun runs the selected suites, package after package and row after
// row, and keeps the status of each process.
//
// A row gets a process of its own: a test binary that runs into its time
// limit panics, and the panic loses the verdict of every subtest whose
// parent has not ended and skips their cleanup. Per row, that costs the one
// row. A failed, timed-out or crashed row does not stop the rows after it;
// an interrupt stops after the row it reaches.
type suiteRun struct {
	sel       selection
	preflight bool
	log       io.Writer
	// interrupted reports whether a signal interrupted the run.
	interrupted func() bool
	now         func() time.Time
	// list lists the tests of a package's suite that a pattern matches.
	list func(pkg, pattern string) string
	// exec runs a package's suite with the test flags and returns its status.
	exec func(pkg string, rerun bool, args []string) int

	// codes holds each process's exit status in the order they ran; a
	// row's rerun puts its status in the place of the first attempt's, so
	// the run's status is of each row's last process.
	codes   []int
	rowSlot map[string]int
	rowsRun int
	stopped bool
}

// isInterrupted reports an interrupt, of the run or of a process.
func (s *suiteRun) isInterrupted() bool {
	return s.stopped || s.interrupted()
}

// first runs the selection in each package.
func (s *suiteRun) first(packages []string) {
	var filter []string
	if s.sel.others != "" {
		filter = []string{"-test.run", s.sel.others}
	}

	rowTests := s.sel.rowTests()

	skip := s.sel.skipped
	if rowTests != "" {
		skip = rowTests
		if s.sel.skipped != "" {
			skip += "|" + s.sel.skipped
		}
	}

	for _, pkg := range packages {
		if s.isInterrupted() {
			break
		}

		rest := slices.Clone(filter)

		if len(s.sel.rows) > 0 {
			tests := strings.Split(s.list(pkg, rowTests), "\n")

			for _, row := range s.sel.rows {
				if s.isInterrupted() {
					break
				}

				test, _, _ := strings.Cut(row, "/")
				if len(test) < 2 || !slices.Contains(tests, test[1:len(test)-1]) {
					continue
				}

				s.rowsRun++
				s.runSuite(pkg, row, false, "-test.run", row)
			}

			if s.isInterrupted() {
				break
			}
		}

		if skip != "" {
			rest = append(rest, "-test.skip", skip)
		}

		if s.sel.scenario != "" && s.sel.others == "" {
			continue
		}

		s.runSuite(pkg, "", false, rest...)
	}
}

// wantsReruns reports whether the run may run a row again: a run, not a
// preflight, that no signal stopped, which ran a row.
func (s *suiteRun) wantsReruns() bool {
	return !s.preflight && !s.isInterrupted() && len(s.rowSlot) > 0
}

// reruns runs again, once, the rows Go read from the whole log
// (livetest.RerunRows), each a line of its package, its pattern and the
// cause, tab-separated: a row that failed on a host its jobs could not
// reach, and on nothing else. That is after everything else the run
// selected, so a resolver that stopped answering for a couple of minutes
// has had them. Only a row this run ran is run again, and a rerun never
// is. The rerun's process is the row's result.
func (s *suiteRun) reruns(rows string) {
	for line := range strings.SplitSeq(rows, "\n") {
		fields := strings.SplitN(line, "\t", 3)
		fields = append(fields, "", "", "")
		pkg, row, cause := fields[0], fields[1], fields[2]

		if _, ran := s.rowSlot[pkg+"\t"+row]; row == "" || !ran {
			continue
		}

		if s.isInterrupted() {
			break
		}

		_, _ = fmt.Fprintf(s.log, "Live cause: %s: %s; the row failed and runs again once\n", row, cause)
		s.runSuite(pkg, row, true, "-test.run", row)
	}
}

// runSuite runs a package's suite once between the package records the
// classifier reads a process by. A row's process ends with the row's line,
// for whoever watches the run: how the process ended, how long it took and
// the pattern that reruns the row; the classifier takes the line for the
// mark of a row's process. A rerun is marked in the log.
func (s *suiteRun) runSuite(pkg, row string, rerun bool, args ...string) {
	began := s.now()

	_, _ = fmt.Fprintf(s.log, "FORGE_CI_LIVE_PACKAGE_BEGIN %s\n", pkg)

	if rerun {
		_, _ = fmt.Fprintf(s.log, "FORGE_CI_LIVE_RERUN %s\n", row)
	}

	code := s.exec(pkg, rerun, args)

	if row != "" {
		ended := "passed"

		switch {
		case code == 130:
			ended = "interrupted"
		case code != 0:
			ended = "failed"
		}

		took := int(s.now().Sub(began) / time.Second)
		_, _ = fmt.Fprintf(s.log, "FORGE_CI_LIVE_ROW %s %dm%02ds %s\n", ended, took/60, took%60, row)
	}

	_, _ = fmt.Fprintf(s.log, "FORGE_CI_LIVE_PACKAGE_END %s\n", pkg)

	if rerun {
		s.codes[s.rowSlot[pkg+"\t"+row]] = code
	} else {
		if row != "" {
			if s.rowSlot == nil {
				s.rowSlot = map[string]int{}
			}

			s.rowSlot[pkg+"\t"+row] = len(s.codes)
		}

		s.codes = append(s.codes, code)
	}

	if code == 130 {
		s.stopped = true
	}
}

// status is the run's status before classification: the last process's
// that failed, or 1 when a selected row ran in no package.
func (s *suiteRun) status() int {
	status := 0

	for _, code := range s.codes {
		if code != 0 {
			status = code
		}
	}

	if !s.isInterrupted() && s.rowsRun != len(s.sel.rows) {
		_, _ = fmt.Fprintf(s.log, "live: %d of %d selected rows ran: no test binary has the test of the others\n", s.rowsRun, len(s.sel.rows))

		status = 1
	}

	return status
}
