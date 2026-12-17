// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const acceptedLane = `{"accepted":true,"package_passed":true,
	"required":["TestGate/a"],"passed":["TestGate/a","TestGate/b","TestOther/b/report"]}`

func writeFixture(t *testing.T, root, file, content string) {
	t.Helper()
	name := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRecount(t *testing.T) {
	root := t.TempDir()
	for _, lane := range []string{"batch/lane-1", "lane-2", "lane-3"} {
		writeFixture(t, root, lane+"/verdict.json", acceptedLane)
		writeFixture(t, root, lane+"/run.log", "log")
	}
	writeFixture(t, root, "batch/inputs.txt", "")
	writeFixture(t, root, "lane-2/inputs.txt", "pins")
	writeFixture(t, root, "lane-3/verdict.json", strings.Replace(acceptedLane, "TestOther/b/report", "TestThird/c", 1))
	writeFixture(t, root, "broken/verdict.json", "{")
	writeFixture(t, root, "missing/verdict.json", acceptedLane)
	writeFixture(t, root, "empty/verdict.json", acceptedLane)
	writeFixture(t, root, "empty/run.log", "")
	writeFixture(t, root, "directory/verdict.json", acceptedLane)
	writeFixture(t, root, "directory/run.log/file", "log")
	writeFixture(t, root, "linked/verdict.json", acceptedLane)
	for link, target := range map[string]string{
		"alias": "batch", "linked/run.log": "../lane-2/run.log",
		"lane-3/inputs.txt": "../lane-2/inputs.txt", "verdict.json": "lane-2/verdict.json",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	if err := recount(root, &out); err != nil {
		t.Fatal(err)
	}
	const want = `Accepted: invocations=3 leaves=4 names=3
With inputs.txt: invocations=2 leaves=3 names=2
Without inputs.txt: invocations=1 leaves=3 names=2
Excluded: malformed=1 unpaired=4 rejected=0
`
	if out.String() != want {
		t.Fatalf("got:\n%swant:\n%s", out.String(), want)
	}
	if err := recount(filepath.Join(root, "alias", "lane-1"), io.Discard); err == nil {
		t.Fatal("followed a symlink in the evidence root")
	}
}

func TestRecountRejectsParentComponents(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "batch/verdict.json", acceptedLane)
	if err := os.Symlink("batch", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	// Preserve the raw argument: filepath.Join would remove the link.
	for _, suffix := range []string{"/link/../batch", "/batch/.."} {
		if err := recount(root+suffix, io.Discard); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("recount root ending in %q: got %v, want invalid path", suffix, err)
		}
	}
}

func TestRecountMalformedDecisions(t *testing.T) {
	for _, data := range []string{
		`{}`,
		`{"package_passed":false}`,
		`{"accepted":false}`,
		`{"accepted":null,"package_passed":false}`,
		`{"accepted":false,"package_passed":null}`,
	} {
		root := t.TempDir()
		writeFixture(t, root, "verdict.json", data)
		var out strings.Builder
		if err := recount(root, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "malformed=1 unpaired=0 rejected=0") {
			t.Errorf("%s: %s", data, out.String())
		}
	}
}

func TestDuplicateVerdictDecision(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "verdict.json", strings.Replace(acceptedLane, "{", `{"accepted":false,`, 1))
	writeFixture(t, root, "run.log", "log")

	var out strings.Builder
	if err := recount(root, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "malformed=1 unpaired=0 rejected=0") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := uncovered(root, strings.NewReader("TestGate\n"+listOK), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "TestGate\n" {
		t.Fatalf("got %q, want TestGate uncovered", out.String())
	}
}

func TestRecountFailedPackage(t *testing.T) {
	root := t.TempDir()
	// A package can fail before any leaves run, leaving all outcome lists null.
	if err := record(strings.NewReader(`{"Action":"fail"}`), io.Discard, root, "TestGate/a"); !errors.Is(err, errIncomplete) {
		t.Fatalf("record failed package: %v", err)
	}
	var out strings.Builder
	if err := recount(root, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "malformed=0 unpaired=0 rejected=1") {
		t.Fatal(out.String())
	}
}

func TestRecountRejectsIncompleteEvidence(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"rejected", `"accepted":true`, `"accepted":false`},
		{"package", `"package_passed":true`, `"package_passed":false`},
		{"no plan", `["TestGate/a"]`, `[]`},
		{"missing required", `["TestGate/a"]`, `["TestGate/a","TestGate/c"]`},
		{"unmet", `{`, `{"unmet":["TestGate/a"],`},
		{"interrupted", `{`, `{"interrupted":true,`},
		{"leaf failure", `{`, `{"failed":["TestGate/c"],`},
		{"cleanup failure", `{`, `{"other_failures":["TestGate"],`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, "verdict.json", strings.Replace(acceptedLane, tc.old, tc.replacement, 1))
			writeFixture(t, root, "run.log", "log")
			var out strings.Builder
			if err := recount(root, &out); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(out.String(), "Accepted: invocations=0 ") || !strings.Contains(out.String(), "rejected=1") {
				t.Fatal(out.String())
			}
		})
	}
}
