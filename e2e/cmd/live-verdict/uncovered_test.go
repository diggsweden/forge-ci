// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"strings"
	"testing"
)

const listOK = "ok  \tgithub.com/diggsweden/forge-ci/e2e/tests/live\t0.017s\n"

func TestUncovered(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "batch/good/verdict.json", strings.Replace(acceptedLane, "{", `{"skipped":["TestOther/c"],`, 1))
	writeFixture(t, root, "batch/good/run.log", "log")
	writeFixture(t, root, "missing/verdict.json", strings.ReplaceAll(acceptedLane, "TestGate", "TestUnpaired"))
	rejected := strings.ReplaceAll(acceptedLane, "TestGate", "TestRejected")
	writeFixture(t, root, "bad/verdict.json", strings.Replace(rejected, `"accepted":true`, `"accepted":false`, 1))
	writeFixture(t, root, "bad/run.log", "log")
	partial := strings.ReplaceAll(acceptedLane, "TestGate", "TestPartial")
	writeFixture(t, root, "partial/verdict.json", strings.Replace(partial, `["TestPartial/a"]`, `["TestPartial/a","TestPartial/c"]`, 1))
	writeFixture(t, root, "partial/run.log", "log")

	const listing = `TestUnpaired
TestOfflineChecks
TestCleanup
TestPreflight
TestGate
TestOther
TestRejected
TestPartial
TestHostedBuild_Smoke
TestGitHub_Smoke
TestHostedBuild_Smoke
`
	const want = "TestGitHub_Smoke\nTestHostedBuild_Smoke\nTestPartial\nTestRejected\nTestUnpaired\n"
	for _, suffix := range []string{"", listOK, strings.Replace(listOK, "0.017s", "(cached)", 1)} {
		var out strings.Builder
		if err := uncovered(root, strings.NewReader(listing+suffix), &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
	}
}

func TestUncoveredRejectsInvalidListing(t *testing.T) {
	root := t.TempDir()
	for _, listing := range []string{
		"", listOK, "TestOfflineOnly\n" + listOK, "TestGate/a\n", "Testing\n",
		"TestGate\nFAIL\n", "TestGate\nok invalid\n", "TestGate\n\n",
		"TestGate\n" + strings.Replace(listOK, "0.017s", "FAIL", 1),
		"TestGate\n" + strings.Replace(listOK, "/live", "/other", 1),
		"TestGate\n" + listOK + "TestOther\n", "TestGate\n" + listOK + listOK,
	} {
		var out strings.Builder
		err := uncovered(root, strings.NewReader(listing), &out)
		if !errors.Is(err, errListing) || out.Len() != 0 {
			t.Errorf("listing %q: got %q, %v", listing, out.String(), err)
		}
	}
}
