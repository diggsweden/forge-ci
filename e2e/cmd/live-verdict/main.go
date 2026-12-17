// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Command live-verdict consumes go test -json from one live scenario package.
// Go reports a passing parent even if every selected endpoint skipped.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

func main() {
	// Both stdin and --run must drain events and reject the lane on EPIPE.
	signal.Ignore(syscall.SIGPIPE)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errInterrupted) {
			os.Exit(130)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	switch len(args) {
	case 0:
		return verdict(os.Stdin, os.Stdout)
	case 2:
		switch args[0] {
		case "--recount":
			return recount(args[1], os.Stdout)
		case "--uncovered":
			if args[1] != "" {
				return uncovered(args[1], os.Stdin, os.Stdout)
			}
		case "--check":
			return checkPlan(args[1], os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR"), strings.Fields(os.Getenv("FORGE_CI_E2E_REQUIRED_TESTS")))
		}
	case 4:
		if args[0] == "--run" {
			return runLane(args[1], args[2], args[3])
		}
	}

	return errUsage
}

var errIncomplete = errors.New("live run requires a completed package and at least one passing scenario")
var errMissingPlan = errors.New("acceptance evidence requires exact leaves in FORGE_CI_E2E_REQUIRED_TESTS")
var errMissingEvidence = errors.New("required tests need an existing absolute FORGE_CI_E2E_EVIDENCE_DIR")
var errUsage = errors.New("usage: live-verdict [--check SELECTOR | --run TAGS SKIP SELECTOR | --recount ROOT | --uncovered ROOT]")
var errSelector = errors.New("select a live test explicitly; use '.' to select all tests")

const failedAction = "fail"

// Check the operator's plan before starting any jobs, not in the pipeline
// consuming their results. With neither input the run is exploratory.
func checkPlan(selector, root string, required []string) error {
	if strings.TrimSpace(selector) == "" {
		return errSelector
	}
	if root == "" && len(required) == 0 {
		return nil
	}
	if len(required) == 0 {
		return errMissingPlan
	}
	if !filepath.IsAbs(root) {
		return errMissingEvidence
	}
	if err := checkRequiredNames(selector, required); err != nil {
		return err
	}
	dir, err := makeEvidenceDir(root, ".check-")
	if err != nil {
		return fmt.Errorf("cannot write live evidence: %w", err)
	}

	// #nosec G703 -- remove only the empty probe directory just created.
	return os.Remove(dir)
}

var leafPattern = regexp.MustCompile(`^Test[A-Za-z0-9_]+(/[^/[:space:]]+)+$`)

func invalidLeaf(name string) bool {
	return !leafPattern.MatchString(name) || !scenarioEndpoint(name)
}

func checkRequiredNames(selector string, required []string) error {
	for _, name := range required {
		if invalidLeaf(name) {
			return fmt.Errorf("%w; got %q", errMissingPlan, name)
		}
		if !maySelect(selector, name) {
			return fmt.Errorf("selector %q excludes required test %q: %w", selector, name, errMissingPlan)
		}
	}

	return nil
}

// Go applies -run one slash-separated component at a time. Leave selectors
// with ambiguous separators or alternatives to testing and the final verdict.
func maySelect(selector, name string) bool {
	if strings.ContainsAny(selector, `|[\ `) {
		return true
	}
	parts := strings.Split(name, "/")
	for depth, pattern := range strings.Split(selector, "/") {
		if depth >= len(parts) {
			break // A shorter leaf can still run when a deeper filter is set.
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return true
		}
		if !re.MatchString(parts[depth]) {
			return false
		}
	}

	return true
}

type testEvent struct {
	Action string `json:"Action"`
	Test   string `json:"Test"`
	Output string `json:"Output"`
	Key    string `json:"Key"`
	Value  string `json:"Value"`
}

type results struct {
	declared      map[string]bool
	Passed        []string `json:"passed"`
	Skipped       []string `json:"skipped"`
	Failed        []string `json:"failed"`
	OtherFailures []string `json:"other_failures,omitempty"`
	OtherSkips    []string `json:"other_skips,omitempty"`
	Required      []string `json:"required,omitempty"`
	Unmet         []string `json:"unmet,omitempty"`
	Accepted      bool     `json:"accepted"`
	Interrupted   bool     `json:"interrupted,omitempty"`
	PackagePassed bool     `json:"package_passed"`
	failed        bool
}

func scenarioEndpoint(test string) bool {
	root, _, ok := strings.Cut(test, "/")

	return ok && scenarioName(root)
}

func scenarioName(root string) bool {
	return !strings.HasPrefix(root, "TestOffline") && root != "TestCleanup" && root != "TestPreflight"
}

func (r *results) observe(event testEvent) {
	// A parent's cleanup can fail after every child has passed. Preserve
	// that failure even though the lists below count only terminal leaves.
	if event.Action == failedAction {
		r.failed = true
	}
	if event.Test == "" {
		r.PackagePassed = event.Action == "pass"

		return
	}
	if event.Action == "attr" && event.Key == "live-case" {
		delete(r.declared, event.Test)
		r.declared[event.Test+"/"+event.Value] = true

		return
	}
	r.observeTest(event)
}

func (r *results) observeTest(event testEvent) {
	if !scenarioEndpoint(event.Test) || !r.declared[event.Test] {
		switch event.Action {
		case failedAction:
			r.OtherFailures = append(r.OtherFailures, event.Test)
		case "skip":
			r.OtherSkips = append(r.OtherSkips, event.Test)
		}

		return
	}
	switch event.Action {
	case "pass":
		r.Passed = append(r.Passed, event.Test)
	case "skip":
		r.Skipped = append(r.Skipped, event.Test)
	case failedAction:
		r.Failed = append(r.Failed, event.Test)
	}
}

func verdict(input io.Reader, output io.Writer) error {
	required := strings.Fields(os.Getenv("FORGE_CI_E2E_REQUIRED_TESTS"))

	return record(input, output, os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR"), required...)
}

func record(input io.Reader, output io.Writer, root string, required ...string) error {
	if len(required) > 0 && !filepath.IsAbs(root) {
		return errMissingEvidence
	}
	evidence, err := openEvidence(root, required)
	if err != nil {
		return err
	}
	defer evidence.close()
	summary, err := collect(input, output, evidence)

	return summary.complete(output, evidence, required, err)
}

func collect(input io.Reader, output io.Writer, evidence *laneEvidence) (results, error) {
	decoder := json.NewDecoder(input)
	summary := results{declared: map[string]bool{}}
	var writeErr error
	for {
		var event testEvent
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return summary, errors.Join(writeErr, fmt.Errorf("decode test event: %w", err))
		}
		// Keep draining cleanup events even if either destination fails.
		if event.Action == "output" {
			evidence.appendOutput(event.Output)
		}
		if writeErr == nil {
			_, writeErr = fmt.Fprint(output, event.Output)
		}
		summary.observe(event)
	}

	return summary, writeErr
}

func (summary *results) complete(output io.Writer, evidence *laneEvidence, required []string, failure error) error {
	if failure != nil {
		summary.failed = true
		summary.PackagePassed = false
		summary.Interrupted = errors.Is(failure, errInterrupted)
	}
	if evidence.dir != nil && len(required) > 0 {
		if err := evidence.finishLog(); err != nil {
			summary.failed = true
			failure = errors.Join(failure, err)
		}
	}
	summary.finish(required)
	if evidence.dir != nil {
		if err := summary.save(evidence.dir, output); err != nil {
			return errors.Join(failure, err)
		}
	}

	return errors.Join(failure, summary.report(output, evidence.dir != nil))
}

func (r results) report(output io.Writer, evidence bool) error {
	if len(r.OtherSkips) > 0 {
		if _, err := fmt.Fprintln(output, "Other skipped tests:", strings.Join(r.OtherSkips, ", ")); err != nil {
			return err
		}
	}
	if len(r.OtherFailures) > 0 {
		if _, err := fmt.Fprintln(output, "Other failing tests:", strings.Join(r.OtherFailures, ", ")); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(output, "Live scenario results: %d passed, %d skipped, %d failed\n", len(r.Passed), len(r.Skipped), len(r.Failed)); err != nil {
		return err
	}
	switch {
	case r.Accepted:
		return nil
	case len(r.Unmet) > 0:
		return fmt.Errorf("%w; required tests did not pass: %s", errIncomplete, strings.Join(r.Unmet, ", "))
	case !r.completed():
		return errIncomplete
	case evidence:
		return errMissingPlan
	}
	_, err := fmt.Fprintln(output, "Exploratory run only: no required leaves selected.")

	return err
}

// Required names come from the operator's plan, not from observed test events.
// Matching a parent, skipping the leaf or omitting it entirely is insufficient.
func (r *results) finish(required []string) {
	r.Required = required
	r.Unmet = r.missingRequired()
	// A passing endpoint can be a parent whose children were all filtered
	// out. Only an independently selected set of leaves establishes acceptance.
	r.Accepted = len(required) > 0 && r.completed() && len(r.Unmet) == 0
}

func (r results) missingRequired() []string {
	var missing []string
	for _, name := range r.Required {
		if !slices.Contains(r.Passed, name) {
			missing = append(missing, name)
		}
	}

	return missing
}

func (r results) completed() bool {
	return r.PackagePassed && !r.failed && len(r.Passed) > 0
}

// Keep only test names and outcomes in the machine-readable verdict.
func (r results) save(lane *os.Root, out io.Writer) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	file, err := lane.OpenFile("verdict.json", createExclusive, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(data, '\n'))
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Live verdict:", filepath.Join(lane.Name(), "verdict.json"))

	return err
}
