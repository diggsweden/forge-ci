// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type coverage struct {
	invocations int
	leaves      map[string]bool
	names       map[string]bool
}

func (c coverage) String() string {
	return fmt.Sprintf("invocations=%d leaves=%d names=%d", c.invocations, len(c.leaves), len(c.names))
}

func (c *coverage) add(passed []string) {
	if c.invocations == 0 {
		c.leaves = make(map[string]bool)
		c.names = make(map[string]bool)
	}
	c.invocations++
	for _, test := range passed {
		name, _, _ := strings.Cut(test, "/")
		c.leaves[test] = true
		c.names[name] = true
	}
}

type tally struct {
	all, with, without            coverage
	malformed, unpaired, rejected int
}

// Shadow only the mandatory decisions so missing or null differs from false.
type retainedVerdict struct {
	results
	Accepted      *bool `json:"accepted"`
	PackagePassed *bool `json:"package_passed"`
}

func (r retainedVerdict) malformed() bool {
	return r.Accepted == nil || r.PackagePassed == nil || slices.ContainsFunc(r.Passed, invalidLeaf)
}

// The private event-stream failure flag is not persisted. Check the recorded
// decision as well as the package, failure lists and original plan.
func (r retainedVerdict) qualifies() bool {
	return *r.Accepted && *r.PackagePassed && !r.Interrupted &&
		len(r.Failed) == 0 && len(r.OtherFailures) == 0 && len(r.Unmet) == 0 &&
		len(r.Required) > 0 && len(r.missingRequired()) == 0
}

func checkedEvidenceRoot(dir string) (string, error) {
	// Abs cleans away components that checkDirectory must inspect for links.
	if slices.Contains(strings.Split(filepath.ToSlash(dir), "/"), "..") {
		return "", fmt.Errorf("evidence root must not contain '..' components: %w", fs.ErrInvalid)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}

	return abs, checkDirectory(abs)
}

func (c *tally) walk(dir string) error {
	abs, err := checkedEvidenceRoot(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	return fs.WalkDir(root.FS(), ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Name() != "verdict.json" || !entry.Type().IsRegular() {
			return err
		}

		return c.inspect(root, file)
	})
}

func recount(dir string, out io.Writer) error {
	var counts tally
	if err := counts.walk(dir); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Accepted: %s\nWith inputs.txt: %s\nWithout inputs.txt: %s\nExcluded: malformed=%d unpaired=%d rejected=%d\n",
		counts.all, counts.with, counts.without, counts.malformed, counts.unpaired, counts.rejected)

	return err
}

func (c *tally) inspect(root *os.Root, file string) error {
	data, err := root.ReadFile(file)
	if err != nil {
		return err
	}
	var result retainedVerdict
	// Keep legacy field matching, but never let a later key overwrite a decision.
	err = jsonv2.Unmarshal(data, &result, json.DefaultOptionsV1(), jsontext.AllowDuplicateNames(false))
	switch {
	case err != nil || result.malformed():
		c.malformed++
	case !result.qualifies():
		c.rejected++
	default:
		return c.pair(root, path.Dir(file), result.Passed)
	}

	return nil
}

func (c *tally) pair(root *os.Root, lane string, passed []string) error {
	paired, err := regularFile(root, path.Join(lane, "run.log"), 1)
	if err != nil {
		return err
	}
	if !paired {
		c.unpaired++

		return nil
	}
	inputs, err := hasInputs(root, lane)
	if err != nil {
		return err
	}
	c.all.add(passed)
	if inputs {
		c.with.add(passed)
	} else {
		c.without.add(passed)
	}

	return nil
}

// Reject links in every component before creating or recounting evidence.
func checkDirectory(dir string) error {
	if parent := filepath.Dir(dir); parent != dir {
		if err := checkDirectory(parent); err != nil {
			return err
		}
	}
	// #nosec G703 -- inspect each operator-selected component without following links.
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: %w", dir, fs.ErrInvalid)
	}

	return nil
}

func regularFile(root *os.Root, file string, minSize int64) (bool, error) {
	info, err := root.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	return info.Mode().IsRegular() && info.Size() >= minSize, nil
}

func hasInputs(root *os.Root, lane string) (bool, error) {
	found, err := regularFile(root, path.Join(lane, "inputs.txt"), 0)
	if err != nil || found || lane == "." {
		return found, err
	}

	return regularFile(root, path.Join(path.Dir(lane), "inputs.txt"), 0)
}
