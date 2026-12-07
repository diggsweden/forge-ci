// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeSuites plays the compiled suites of a run: each package's tests, and
// the status of each process by its arguments.
type fakeSuites struct {
	tests     map[string][]string
	status    func(pkg string, args []string, attempt int) int
	calls     []string
	log       strings.Builder
	signal    func() bool
	preflight bool
}

func (f *fakeSuites) run(sel selection, packages []string, rerunRows string) *suiteRun {
	clock := time.Unix(0, 0)
	attempts := map[string]int{}

	run := &suiteRun{
		sel: sel, preflight: f.preflight, log: &f.log,
		interrupted: func() bool { return f.signal != nil && f.signal() },
		now: func() time.Time {
			clock = clock.Add(61 * time.Second)

			return clock
		},
		list: func(pkg, _ string) string {
			return strings.Join(f.tests[pkg], "\n")
		},
		exec: func(pkg string, rerun bool, args []string) int {
			key := pkg + " " + strings.Join(args, " ")
			attempts[key]++

			if rerun {
				f.calls = append(f.calls, "rerun "+key)
			} else {
				f.calls = append(f.calls, key)
			}

			if f.status == nil {
				return 0
			}

			return f.status(pkg, args, attempts[key])
		},
	}

	run.first(packages)

	if run.wantsReruns() {
		run.reruns(rerunRows)
	}

	return run
}

func requireCalls(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Errorf("the suites ran as\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The full profile and a focused run without rows run each package once,
// a focused run under its pattern.
func TestSuiteRun_RunsEachPackageOnce(t *testing.T) {
	t.Parallel()

	full := &fakeSuites{}
	if status := full.run(selection{}, []string{"/p/first", "/p/second"}, "").status(); status != 0 {
		t.Fatalf("status %d", status)
	}

	requireCalls(t, full.calls, "/p/first ", "/p/second ")

	focused := &fakeSuites{status: func(pkg string, _ []string, _ int) int {
		if pkg == "/p/second" {
			return 7
		}

		return 0
	}}

	run := focused.run(selection{scenario: "TestFake", others: "TestFake"}, []string{"/p/first", "/p/second"}, "")
	requireCalls(t, focused.calls, "/p/first -test.run TestFake", "/p/second -test.run TestFake")

	if status := run.status(); status != 7 {
		t.Fatalf("the failed package's status is lost: %d", status)
	}

	for _, pkg := range []string{"/p/first", "/p/second"} {
		if !strings.Contains(focused.log.String(), "FORGE_CI_LIVE_PACKAGE_BEGIN "+pkg+"\nFORGE_CI_LIVE_PACKAGE_END "+pkg+"\n") {
			t.Errorf("missing boundaries for %s:\n%s", pkg, focused.log.String())
		}
	}
}

// A focused run on a prepared directory runs each table row its pattern
// selects as a process of its own, in the package whose binary has the
// row's test, then whatever else the pattern selects in every package. A
// row that fails costs that row: the rows after it run, each prints its
// line when it ends, and the run fails. A row whose test no binary has
// fails the run too.
func TestSuiteRun_RunsEachSelectedRowAsItsOwnProcess(t *testing.T) {
	t.Parallel()

	rows := []string{"^TestTrial$/^one$", "^TestTrial$/^two$", "^TestTrial$/^three$"}
	suites := &fakeSuites{
		tests: map[string][]string{"/p/first": {"TestTrial"}, "/p/second": {"TestElsewhere"}},
		status: func(_ string, args []string, _ int) int {
			if slices.Contains(args, rows[1]) {
				return 2
			}

			return 0
		},
	}

	run := suites.run(selection{scenario: "TestTrial", others: "TestTrial", rows: rows, tableRows: rows}, []string{"/p/first", "/p/second"}, "")
	requireCalls(t, suites.calls, "/p/first -test.run "+rows[0], "/p/first -test.run "+rows[1], "/p/first -test.run "+rows[2],
		"/p/first -test.run TestTrial -test.skip ^TestTrial$", "/p/second -test.run TestTrial -test.skip ^TestTrial$")

	if status := run.status(); status != 2 {
		t.Errorf("status %d", status)
	}

	ended := regexp.MustCompile(`(?m)^FORGE_CI_LIVE_ROW (\S+) (\d+m\d\ds) (.*)$`).FindAllStringSubmatch(suites.log.String(), -1)
	if len(ended) != 3 || ended[0][1] != "passed" || ended[1][1] != "failed" || ended[2][1] != "passed" ||
		ended[0][2] != "1m01s" || ended[0][3] != rows[0] || ended[1][3] != rows[1] || ended[2][3] != rows[2] {
		t.Errorf("the rows ended as %v\n%s", ended, suites.log.String())
	}

	missing := &fakeSuites{tests: map[string][]string{"/p/first": {"TestTrial"}}}

	two := []string{rows[0], "^TestNowhere$/^one$"}
	if status := missing.run(selection{scenario: "Test", others: "Test", rows: two, tableRows: two}, []string{"/p/first"}, "").status(); status != 1 ||
		!strings.Contains(missing.log.String(), "live: 1 of 2 selected rows ran: no test binary has the test of the others\n") {
		t.Errorf("a row whose test no binary has: status %d\n%s", status, missing.log.String())
	}
}

// A run set below the full one runs its own rows, and beside them only what
// Go says the set runs, with every test of the tables kept out: a test whose
// rows are all outside the set would otherwise run whole there. When Go says
// nothing, the rows are the whole run.
func TestSuiteRun_ARunSetLeavesTheTestsOfItsOtherRowsOut(t *testing.T) {
	t.Parallel()

	const (
		row     = "^TestTrial$/^one$/^(private)$"
		android = "^TestTrial$/^private-android$/^hello-android$/^pull-request$/^kaniko$/^(private)$"
	)

	for others, want := range map[string][]string{
		"^TestScenario$": {"/p/first -test.run " + row, "/p/first -test.run ^TestScenario$ -test.skip ^TestTrial$|^TestElsewhere$",
			"/p/second -test.run ^TestScenario$ -test.skip ^TestTrial$|^TestElsewhere$"},
		"": {"/p/first -test.run " + row},
	} {
		suites := &fakeSuites{tests: map[string][]string{"/p/first": {"TestTrial"}, "/p/second": {"TestElsewhere"}}}
		sel := selection{scenario: "Test", others: others, rows: []string{row}, tableRows: []string{row, android, "^TestElsewhere$/^two$"}}

		if status := suites.run(sel, []string{"/p/first", "/p/second"}, "").status(); status != 0 {
			t.Errorf("others %q: status %d", others, status)
		}

		requireCalls(t, suites.calls, want...)
	}
}

// A row Go leaves out runs nowhere: its test is a table's, so the run of
// everything else skips it, even when Go left out every row of that test.
func TestSuiteRun_ARowLeftOutRunsNowhere(t *testing.T) {
	t.Parallel()

	const (
		row     = "^TestTrial$/^one$"
		leftOut = "FORGE_CI_LIVE_LEFT_OUT TestElsewhere/private/demo/release/buildah/restricted-v2: endpoint forgejo publishes no pool on linux/amd64"
	)

	rows, left := readFocusedRows(row + "\n\n" + leftOut + "\n")
	if !slices.Equal(rows, []string{row}) || !slices.Equal(left, []string{leftOut}) {
		t.Fatalf("read rows %q and left-out lines %q", rows, left)
	}

	suites := &fakeSuites{tests: map[string][]string{"/p/first": {"TestTrial"}, "/p/second": {"TestElsewhere"}}}
	sel := selection{scenario: "Test", others: "Test", rows: rows, leftOut: left, tableRows: rows, tableLeftOut: left}

	suites.run(sel, []string{"/p/first", "/p/second"}, "")
	requireCalls(t, suites.calls, "/p/first -test.run "+row, "/p/first -test.run Test -test.skip ^TestTrial$|^TestElsewhere$",
		"/p/second -test.run Test -test.skip ^TestTrial$|^TestElsewhere$")
}

// A delta run of the full set runs what the pattern matches beside its rows
// less the tables' tests and the scenarios Go says its set after ran.
func TestSuiteRun_ADeltaRunSkipsWhatItsSetAfterRan(t *testing.T) {
	t.Parallel()

	const row = "^TestTrial$/^one$"

	suites := &fakeSuites{tests: map[string][]string{"/p/first": {"TestTrial"}}}
	suites.run(selection{scenario: "Test", others: "Test", skipped: "^TestLane$", rows: []string{row}, tableRows: []string{row}}, []string{"/p/first"}, "")
	requireCalls(t, suites.calls, "/p/first -test.run "+row, "/p/first -test.run Test -test.skip ^TestTrial$|^TestLane$")
}

// A row Go reads as failed on an unavailable dependency alone runs again
// once, after the run's other rows and the rest of the selection, marked in
// the log and told why. Its rerun is the row's result. Nothing else runs
// again: not a row this run did not run, not a preflight's and not after
// an interrupt.
func TestSuiteRun_RerunsTheRowsGoNamesOnce(t *testing.T) {
	t.Parallel()

	row := func(name string) string { return "^TestTrial$/^" + name + "$" }
	cause := "infrastructure: name resolution (github.com)"

	for _, tc := range []struct {
		name      string
		rows      []string
		failing   map[string]int // how many attempts of a row fail
		rerun     string
		preflight bool
		status    int
		reruns    []string
	}{
		{"the rerun passes", []string{"flaky", "one"}, map[string]int{"flaky": 1}, "/p/first\t" + row("flaky") + "\t" + cause, false, 0, []string{"flaky"}},
		{"the rerun fails", []string{"down", "one"}, map[string]int{"down": 2}, "/p/first\t" + row("down") + "\t" + cause, false, 1, []string{"down"}},
		{"only a row the run ran", []string{"one"}, nil, "/p/first\t" + row("other") + "\t" + cause + "\n/p/second\t" + row("one") + "\t" + cause, false, 0, nil},
		{"a preflight", []string{"flaky"}, map[string]int{"flaky": 1}, "/p/first\t" + row("flaky") + "\t" + cause, true, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rows := make([]string, 0, len(tc.rows))
			want := make([]string, 0, len(tc.rows)+1+len(tc.reruns))

			for _, name := range tc.rows {
				rows = append(rows, row(name))
				want = append(want, "/p/first -test.run "+row(name))
			}

			want = append(want, "/p/first -test.run TestTrial -test.skip ^TestTrial$")
			for _, name := range tc.reruns {
				want = append(want, "rerun /p/first -test.run "+row(name))
			}

			suites := &fakeSuites{
				preflight: tc.preflight,
				tests:     map[string][]string{"/p/first": {"TestTrial"}},
				status: func(_ string, args []string, attempt int) int {
					for name, failing := range tc.failing {
						if slices.Contains(args, row(name)) && attempt <= failing {
							return 1
						}
					}

					return 0
				},
			}

			sel := selection{scenario: "TestTrial", others: "TestTrial", rows: rows, tableRows: rows}
			run := suites.run(sel, []string{"/p/first"}, tc.rerun)

			requireCalls(t, suites.calls, want...)

			if status := run.status(); status != tc.status {
				t.Errorf("status %d, want %d", status, tc.status)
			}

			log := suites.log.String()
			if got := strings.Count(log, "\nFORGE_CI_LIVE_RERUN "); got != len(tc.reruns) {
				t.Errorf("%d rerun marks in the log, want %d\n%s", got, len(tc.reruns), log)
			}

			for _, name := range tc.reruns {
				why := "\nLive cause: " + row(name) + ": " + cause + "; the row failed and runs again once\nFORGE_CI_LIVE_PACKAGE_BEGIN /p/first\nFORGE_CI_LIVE_RERUN " + row(name) + "\n"
				if !strings.Contains(log, why) {
					t.Errorf("the log lacks %q:\n%s", why, log)
				}
			}
		})
	}
}

// An interrupt stops the run after the process it reaches: no other row,
// package or rerun runs. A process that ends with 130 is an interrupt too.
func TestSuiteRun_AnInterruptStopsAfterTheProcessItReaches(t *testing.T) {
	t.Parallel()

	rows := []string{"^TestTrial$/^one$", "^TestTrial$/^two$"}
	sel := selection{scenario: "TestTrial", others: "TestTrial", rows: rows, tableRows: rows}
	rerun := "/p/first\t" + rows[0] + "\tcause"

	signalled := false
	suites := &fakeSuites{
		tests:  map[string][]string{"/p/first": {"TestTrial"}},
		signal: func() bool { return signalled },
		status: func(_ string, _ []string, _ int) int {
			signalled = true

			return 1
		},
	}

	run := suites.run(sel, []string{"/p/first", "/p/second"}, rerun)
	requireCalls(t, suites.calls, "/p/first -test.run "+rows[0])

	if status := run.status(); status != 1 || strings.Contains(suites.log.String(), "selected rows ran") {
		t.Errorf("status %d\n%s", status, suites.log.String())
	}

	ended := &fakeSuites{
		tests:  map[string][]string{"/p/first": {"TestTrial"}},
		status: func(_ string, _ []string, _ int) int { return 130 },
	}

	run = ended.run(sel, []string{"/p/first", "/p/second"}, rerun)
	requireCalls(t, ended.calls, "/p/first -test.run "+rows[0])

	if !run.isInterrupted() || !strings.Contains(ended.log.String(), "FORGE_CI_LIVE_ROW interrupted ") {
		t.Errorf("a process that ended with 130 did not interrupt the run:\n%s", ended.log.String())
	}
}
