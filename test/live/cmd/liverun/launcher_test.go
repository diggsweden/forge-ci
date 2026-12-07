// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The log's header quotes as it always has, with bash's printf %q.
func TestShellQuote_IsBashPrintfQ(t *testing.T) {
	t.Parallel()

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("requires bash")
	}

	values := []string{"", "plain", "/absolute/consumer", "^TestTrial$/^one$", "a b", "it's", `"x"`, `a\b`, "~home", "a=~b", "a:~b", "a~b",
		"#first", "a#b", "a,b", "x=y", "TestA|TestB", "(x)", "{x}", "[x]", "*?", "!", "&;<>`", "tab\tx", "nl\nx", "\x01", "\x1b[0m", "é", "a\x7fb",
		"\xff", "é\n"}
	for c := byte(' '); c < 0x7f; c++ {
		values = append(values, string(c), "a"+string(c)+"b")
	}

	for _, value := range values {
		command := exec.CommandContext(t.Context(), bash, "-c", `printf %q "$1"`, "quote", value)
		command.Env = []string{"LC_ALL=C.UTF-8"}

		want, err := command.Output()
		if err != nil {
			t.Fatal(err)
		}

		if got := shellQuote(value); got != string(want) {
			t.Errorf("shellQuote(%q) = %s, bash says %s", value, got, want)
		}
	}
}

// One endpoint's run takes live.lock shared and its account's lock: another
// endpoint overlaps, a second Forgejo among them, and so does the same
// endpoint as another lab account; the same account and a run of both
// forges are refused, as is a run of both forges beside any other.
//
// Not parallel: a child another test forks holds every open file until it
// execs, and with it a lock this test has just released.
func TestTakeLocks_ProviderLanesOverlapAndConflictingScopesRefuse(t *testing.T) {
	dir := t.TempDir()

	held, err := takeLocks(dir, "forgejo", "forgejo", "forgeci", os.Stderr)
	if err != nil || len(held) != 2 {
		t.Fatalf("the first lane: %v %v", held, err)
	}

	for _, lane := range []struct {
		scope, endpoint, account string
		refused                  string
	}{
		{"gitlab", "gitlab", "forgeci", ""}, {"forgejo", "arbinel", "forgeci", ""}, {"forgejo", "forgejo", "forgeci2", ""},
		{"forgejo", "forgejo", "forgeci", "another forgejo live run as forgeci holds " + filepath.Join(dir, "live-forgejo-forgeci.lock")},
		{"all", "", "", "another live run holds " + filepath.Join(dir, "live.lock")},
		{"forgejo", "forgejo", "Forge CI", `the forgejo lab account Forge\ CI cannot name a lock`},
	} {
		var stderr strings.Builder

		locks, err := takeLocks(dir, lane.scope, lane.endpoint, lane.account, &stderr)
		if lane.refused == "" && err != nil || lane.refused != "" && (statusOf(err) != 2 || !strings.Contains(stderr.String(), lane.refused)) {
			t.Errorf("%s %s as %s beside forgejo: %v %q", lane.scope, lane.endpoint, lane.account, err, stderr.String())
		}

		for _, lock := range locks {
			_ = lock.Close()
		}
	}

	for _, lock := range held {
		_ = lock.Close()
	}

	// Closed, the locks are free, and their files stay.
	all, err := takeLocks(dir, "all", "", "", os.Stderr)
	if err != nil {
		t.Fatalf("a run of both forges after the lane: %v", err)
	}

	_ = all[0].Close()

	if _, err := os.Stat(filepath.Join(dir, "live-forgejo-forgeci.lock")); err != nil {
		t.Errorf("the account lock file is gone: %v", err)
	}
}

// Only the run directories older than the retention go.
func TestPruneRunDirs_PrunesOnlyOldRunDirectories(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	old := filepath.Join(root, "20200101T000000Z-1")
	recent := filepath.Join(root, "20200101T000000Z-2")
	edge := filepath.Join(root, "20200101T000000Z-3")
	foreign := filepath.Join(root, "notes")
	oldFile := filepath.Join(root, "20200101T000000Z-4")

	for _, dir := range []string{old, recent, edge, foreign} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(oldFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for path, age := range map[string]time.Duration{old: 40 * 24 * time.Hour, foreign: 40 * 24 * time.Hour, oldFile: 40 * 24 * time.Hour, edge: 5*24*time.Hour + 23*time.Hour} {
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	if err := pruneRunDirs(root, now); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old run directory survived: %v", err)
	}

	for _, kept := range []string{recent, edge, foreign, oldFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was pruned: %v", kept, err)
		}
	}
}

// The header names the run and the inputs set, and quotes their values.
func TestHeader_RecordsTheRunAndTheInputsSet(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"LAB_ENDPOINTS": "forgejo", "FORGE_CI_LIVE_CONSUMER": "/absolute/consumer", "FORGE_CI_LIVE_CONSUMER_SETTINGS": "version=0.2.0\nCI_JOB_IMAGE=x",
		"FORGE_CI_LIVE_SET": "full", "FORGE_CI_LIVE_AFTER": "medium",
	}
	run := &liveRun{
		profile: "focused", scenario: "^TestTrial$", preflight: true, providerScope: "forgejo", startedAt: "2026-12-06T00:00:00Z",
		sourceCommit: "unavailable", report: "live preflight: report", selection: selection{leftOut: []string{"FORGE_CI_LIVE_LEFT_OUT row: why"}},
	}

	want := "started_at=2026-12-06T00:00:00Z\nsource_commit=unavailable\nprofile=focused\nprovider=forgejo\nendpoints=forgejo\n" +
		"scenario=\\^TestTrial\\$\npreflight=1\nforge_ci_live_consumer=/absolute/consumer\n" +
		"forge_ci_live_consumer_settings=$'version=0.2.0\\nCI_JOB_IMAGE=x'\nforge_ci_live_set=full\nforge_ci_live_after=medium\n" +
		"live preflight: report\nFORGE_CI_LIVE_LEFT_OUT row: why\n"
	if got := header(run, func(name string) string { return env[name] }); got != want {
		t.Errorf("header:\n%s\nwant:\n%s", got, want)
	}
}

func TestReadClassification(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]struct {
		status  int
		verdict string
	}{
		"0 passed":                       {0, "passed"},
		"1 skipped: no scenario ran":     {1, "skipped: no scenario ran"},
		"1 failed\nsecond line":          {1, "failed"},
		"not a status":                   {1, "a status"},
		"0 passed: 1 row(s) on a rerun": {0, "passed: 1 row(s) on a rerun"},
	} {
		if status, verdict := readClassification(line); status != want.status || verdict != want.verdict {
			t.Errorf("readClassification(%q) = %d %q, want %d %q", line, status, verdict, want.status, want.verdict)
		}
	}
}

// Before the suite phase a signal ends the launcher with the cleanup and
// 128+signal, after the command in the foreground; in it, a signal is
// recorded and sent on to the suite.
func TestSupervisor_SignalsEndTheLauncherUntilTheSuiteRuns(t *testing.T) {
	t.Parallel()

	cleaned := false
	exited := -1
	sv := &supervisor{cleanups: []func(){func() { cleaned = true }}, exit: func(status int) { exited = status }}

	sv.mu.Lock()
	sv.busy = true
	sv.mu.Unlock()

	sv.signal(15)

	if cleaned || exited != -1 {
		t.Fatal("a signal ended the launcher before its foreground command ended")
	}

	if err := sv.foreground(exec.CommandContext(t.Context(), "true")); err != nil {
		t.Fatal(err)
	}

	if !cleaned || exited != 143 {
		t.Fatalf("cleaned %v, exited %d", cleaned, exited)
	}

	trapped := &supervisor{exit: func(int) { t.Error("a signal in the suite phase ended the launcher") }}
	trapped.trap()
	trapped.signal(2)

	if !trapped.isInterrupted() {
		t.Error("a signal in the suite phase was not recorded")
	}
}
