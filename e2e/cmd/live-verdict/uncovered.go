// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
)

var errListing = errors.New("expected a nonempty listing of live scenario names")
var listedTest = regexp.MustCompile(`^Test[A-Z0-9_][A-Za-z0-9_]*$`)
var packageOK = regexp.MustCompile(`^ok[ \t]+github\.com/diggsweden/forge-ci/e2e/tests/live[ \t]+([0-9]+\.[0-9]+s|\(cached\))$`)

// Accept bare names or one go test -list stream ending in a successful result.
func listedScenarios(input io.Reader) (map[string]bool, error) {
	names := make(map[string]bool)
	scanner := bufio.NewScanner(input)
	finished := false
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case finished:
			return nil, fmt.Errorf("%w: data after package result", errListing)
		case packageOK.MatchString(line):
			finished = true
		case !listedTest.MatchString(line):
			return nil, fmt.Errorf("%w: invalid line %q", errListing, line)
		case scenarioName(line):
			names[line] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errListing
	}

	return names, nil
}

func uncovered(dir string, input io.Reader, out io.Writer) error {
	names, err := listedScenarios(input)
	if err != nil {
		return err
	}
	var counts tally
	if err := counts.walk(dir); err != nil {
		return err
	}
	for name := range counts.all.names {
		delete(names, name)
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if _, err := fmt.Fprintln(out, name); err != nil {
			return err
		}
	}

	return nil
}
