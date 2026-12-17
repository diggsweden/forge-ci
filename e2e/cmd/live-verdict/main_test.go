// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuardBoundsUnresponsiveBuild(t *testing.T) {
	guard := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "5")
	start := time.Now()
	_, err := runGuarded(cmd, guard, cancel, 50*time.Millisecond, &laneEvidence{})
	var exit *exec.ExitError
	if !errors.As(err, &exit) || time.Since(start) >= 4*time.Second {
		t.Fatalf("expected forced exit after cleanup grace: %v", err)
	}
	if _, err := os.Stat(guard); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancellation guard still present")
	}
}

func TestActiveLaneInterruption(t *testing.T) {
	if os.Getenv("FORGE_CI_INTERRUPT_FIXTURE") == "launcher" {
		t.Setenv("PATH", os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR"))
		os.Args = []string{"live-verdict", "--run", "live", "^$", "^TestGate$"}
		main()

		return
	}

	// Signal only the launcher. The isolated child must see the guard go
	// away and finish reporting cleanup before the launcher saves evidence.
	const stub = `#!/bin/sh
set -eu
test -d "$FORGE_CI_E2E_LANE_GUARD"
echo '{"Action":"attr","Test":"TestGate","Key":"live-case","Value":"gitlab"}'
echo '{"Action":"run","Test":"TestGate/gitlab"}'
kill -TERM "$PPID"
i=0
while test "$i" -lt 100; do
  if ! test -d "$FORGE_CI_E2E_LANE_GUARD"; then
    echo '{"Action":"output","Output":"cleanup finished"}'
    echo '{"Action":"fail","Test":"TestGate/gitlab"}'
    echo '{"Action":"fail"}'
    exit 1
  fi
  /bin/sleep 0.05
  i=$((i+1))
done
exit 2
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestActiveLaneInterruption$")
	cmd.Env = []string{"FORGE_CI_INTERRUPT_FIXTURE=launcher", "TMPDIR=" + dir,
		"FORGE_CI_E2E_EVIDENCE_DIR=" + dir, "FORGE_CI_E2E_REQUIRED_TESTS=TestGate/gitlab"}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 130 {
		t.Fatalf("expected interrupted exit, got %v: %s", err, out)
	}
	got := readVerdict(t, dir)
	checkLog(t, dir, "cleanup finished")
	if !got.Interrupted || got.Accepted || got.PackagePassed ||
		len(got.Failed) != 1 || got.Failed[0] != "TestGate/gitlab" ||
		len(got.Unmet) != 1 || got.Unmet[0] != "TestGate/gitlab" {
		t.Fatalf("missing interrupted leaf or cleanup result: %+v", got)
	}
}

func TestDedicatedWatchdog(t *testing.T) {
	dir := t.TempDir()
	const stub = `#!/bin/sh
printf '%s\n' "$@" > "$FORGE_CI_E2E_EVIDENCE_DIR/args"
echo '{"Action":"output","Output":"running"}'
echo '{"Action":"attr","Test":"TestSelf_RuntimeImages","Key":"live-case","Value":"gitlab"}'
echo '{"Action":"attr","Test":"TestSelf_RuntimeImages","Key":"live-case","Value":"forgejo"}'
echo '{"Action":"attr","Test":"TestGitLab_RuntimeRelease","Key":"live-case","Value":"gitlab"}'
echo '{"Action":"attr","Test":"TestGitLabRelease_Consecutive","Key":"live-case","Value":"gitlab"}'
echo '{"Action":"attr","Test":"TestGitLabRelease_Consecutive/gitlab","Key":"live-case","Value":"base"}'
printf '{"Action":"pass","Test":"%s"}\n' "$FORGE_CI_E2E_REQUIRED_TESTS"
echo '{"Action":"pass"}'
`
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FORGE_CI_E2E_EVIDENCE_DIR", dir)
	const runtimeSelector = "^TestSelf_RuntimeImages$/^gitlab$"
	const baseSelector = "^TestGitLabRelease_Consecutive$/^gitlab$/^base$"
	for _, tc := range []struct{ endpoints, required, selector, timeout string }{
		{"gitlab,forgejo", "TestSelf_RuntimeImages/gitlab", runtimeSelector, "50m0s"},
		{"gitlab", "TestSelf_RuntimeImages/gitlab", runtimeSelector, "1h40m0s"},
		{"gitlab", "TestGitLab_RuntimeRelease/gitlab", "^TestGitLab_RuntimeRelease$/^gitlab$", "2h10m0s"},
		{"forgejo", "TestSelf_RuntimeImages/gitlab", runtimeSelector, "50m0s"},
		{"forgejo", "TestSelf_RuntimeImages/forgejo", "^TestSelf_RuntimeImages$/^forgejo$", "1h40m0s"},
		{"gitlab,forgejo", "TestGitLabRelease_Consecutive/gitlab/base", baseSelector, "50m0s"},
		{"gitlab", "TestGitLabRelease_Consecutive/gitlab/base", baseSelector, "1h10m0s"},
	} {
		t.Setenv("LAB_ENDPOINTS", tc.endpoints)
		t.Setenv("FORGE_CI_E2E_REQUIRED_TESTS", tc.required)
		if err := runLane("live", "^$", tc.selector); err != nil {
			t.Fatal(err)
		}
		args, err := os.ReadFile(filepath.Join(dir, "args"))
		if err != nil || !strings.Contains(string(args), "-timeout="+tc.timeout+"\n") {
			t.Fatalf("watchdog for %s: %s (%v)", tc.endpoints, args, err)
		}
		if tc.endpoints == "gitlab" && (runLane("live", "^$", ".") == nil || runLane("live,hosted", "^$", tc.selector) == nil) {
			t.Fatalf("extended budget must be confined to %s", tc.selector)
		}
	}
}

func TestPlanBeforeLiveWork(t *testing.T) {
	root := t.TempDir()
	required := []string{"TestGate/forgejo/report"}
	for _, tc := range []struct {
		selector, dir string
		leaves        []string
		ok            bool
	}{
		{"", root, required, false},
		{"TestGate", "", required, false},
		{"TestGate", root, nil, false},
		{"TestGate", filepath.Join(root, "missing"), required, false},
		{"TestGate", root, []string{"TestGate"}, false},
		{"TestGate", root, []string{"TestGate/"}, false},
		{"TestGate", root, []string{"TestGate//report"}, false},
		{"TestGate", root, []string{"other/forgejo"}, false},
		{"^TestOther$", root, required, false},
		{"^TestGate$/^gitlab$", root, required, false},
		{"^TestGate$/^forgejo$/^enforce$", root, required, false},
		{"^TestGate$//^report$", root, required, true},
		{"^TestOther$/gitlab|^TestGate$/forgejo", root, required, true},
		{"^TestGate$/^forgejo$/^report$/^detail$", root, required, true},
		{"TestGate", root, required, true},
		{"TestGate", "", nil, true},
	} {
		if err := checkPlan(tc.selector, tc.dir, tc.leaves); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	if err := record(strings.NewReader(""), io.Discard, "", required...); !errors.Is(err, errMissingEvidence) {
		t.Fatal("verdict did not require evidence for planned leaves")
	}
}

func TestVerdict(t *testing.T) {
	t.Setenv("FORGE_CI_E2E_EVIDENCE_DIR", "")
	t.Setenv("FORGE_CI_E2E_REQUIRED_TESTS", "")
	const done = `{"Action":"pass"}`
	const leaf = `{"Action":"attr","Test":"TestRelease","Key":"live-case","Value":"forgejo"}{"Action":"pass","Test":"TestRelease/forgejo"}`
	for _, tc := range []struct {
		name, events string
		wantPass     bool
	}{
		{"empty selection", done, false},
		{"unmatched nested endpoint", `{"Action":"pass","Test":"TestRelease_CargoAndNode/npm-app"}` + done, false},
		{"unmatched endpoint", `{"Action":"pass","Test":"TestRelease"}` + done, false},
		{"preflight endpoint", `{"Action":"pass","Test":"TestPreflight/gitlab"}` + done, false},
		{"offline only", `{"Action":"pass","Test":"TestOfflinePolicy/go"}` + done, false},
		{"skipped endpoints", `{"Action":"skip","Test":"TestRelease/node/gitlab"}{"Action":"pass","Test":"TestRelease/node"}{"Action":"pass","Test":"TestRelease"}` + done, false},
		{"interrupted", leaf, false},
		{"failed package", leaf + `{"Action":"fail"}`, false},
		{"failed cleanup", leaf + `{"Action":"fail","Test":"TestRelease"}` + done, false},
		{"selected endpoint", leaf + `{"Action":"pass","Test":"TestRelease"}` + done, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verdict(strings.NewReader(tc.events), io.Discard); (err == nil) != tc.wantPass {
				t.Fatalf("unexpected verdict: %v", err)
			}
		})
	}
}

func TestInterruptedVerdict(t *testing.T) {
	const leaf = "TestGate/gitlab"
	for _, input := range []struct {
		stream string
		cause  error
	}{
		{`{"Action":"pass"}`, errInterrupted},
		{`{"Action":"pass"}{"Action":`, nil},
	} {
		root := t.TempDir()
		evidence, err := openEvidence(root, []string{leaf})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(evidence.close)
		summary, err := collect(strings.NewReader(`{"Action":"output","Output":"started"}`+input.stream), io.Discard, evidence)
		summary.Passed = []string{leaf}
		if err = summary.complete(io.Discard, evidence, []string{leaf}, errors.Join(err, input.cause)); err == nil {
			t.Fatal("accepted interrupted or truncated stream")
		}
		got := readVerdict(t, root)
		checkLog(t, root, "started")
		if got.Accepted || got.PackagePassed ||
			got.Interrupted != (input.cause != nil) || len(got.Passed) != 1 || got.Passed[0] != leaf {
			t.Fatal("rejected verdict lost the observed leaf or accepted the package")
		}
	}
}

func readVerdict(t *testing.T, root string) results {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "lane-*", "verdict.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one verdict, got %v: %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var got results
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	return got
}

func TestFilteredConsumerCannotEarnAcceptance(t *testing.T) {
	const parentOnly = `{"Action":"output","Output":"parent"}{"Action":"pass","Test":"TestForgejoLayer_RustDevelopment/forgejo"}{"Action":"pass"}`
	const group = `{"Action":"attr","Test":"TestForgejoLayer_RustDevelopment","Key":"live-case","Value":"forgejo"}{"Action":"attr","Test":"TestForgejoLayer_RustDevelopment/forgejo","Key":"live-case","Value":"private-sha256"}`
	for _, plan := range [][]string{nil, {"TestForgejoLayer_RustDevelopment/forgejo"}, {"TestForgejoLayer_RustDevelopment/forgejo/nonexistent"}} {
		root := t.TempDir()
		if err := record(strings.NewReader(group+parentOnly), io.Discard, root, plan...); err == nil {
			t.Fatal("accepted a filtered consumer")
		}
		files, err := filepath.Glob(filepath.Join(root, "lane-*", "verdict.json"))
		if err != nil || len(files) != 1 {
			t.Fatal("missing verdict")
		}
		data, err := os.ReadFile(files[0])
		if err != nil || !strings.Contains(string(data), `"accepted": false`) {
			t.Fatal("expected a rejected verdict")
		}
	}
}

func TestRequiredLeaves(t *testing.T) {
	const report = `{"Action":"output","Output":"report"}{"Action":"attr","Test":"TestGate/forgejo","Key":"live-case","Value":"report"}{"Action":"pass","Test":"TestGate/forgejo/report"}`
	const skipped = `{"Action":"attr","Test":"TestGate/forgejo","Key":"live-case","Value":"enforce"}{"Action":"skip","Test":"TestGate/forgejo/enforce"}`
	const done = `{"Action":"pass","Test":"TestGate/forgejo"}{"Action":"skip","Test":"TestPromotion_CrossRegistry"}{"Action":"pass"}`
	t.Setenv("FORGE_CI_E2E_REQUIRED_TESTS", "TestGate/forgejo/report\nTestGate/forgejo/enforce")
	for _, tc := range []struct {
		name, second string
		accepted     bool
	}{
		{"missing", "", false},
		{"skipped", skipped, false},
		{"other endpoint", `{"Action":"pass","Test":"TestGate/gitlab/enforce"}`, false},
		{"unmarked pass", `{"Action":"pass","Test":"TestGate/forgejo/enforce"}`, false},
		{"complete", `{"Action":"attr","Test":"TestGate/forgejo","Key":"live-case","Value":"enforce"}{"Action":"pass","Test":"TestGate/forgejo/enforce"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("FORGE_CI_E2E_EVIDENCE_DIR", root)
			err := verdict(strings.NewReader(report+tc.second+done), io.Discard)
			if (err == nil) != tc.accepted {
				t.Fatalf("unexpected result: %v", err)
			}
			files, err := filepath.Glob(filepath.Join(root, "lane-*", "verdict.json"))
			if err != nil || len(files) != 1 {
				t.Fatalf("verdict: %v %v", files, err)
			}
			data, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			var got results
			if err = json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.Accepted != tc.accepted || !got.PackagePassed || len(got.Required) != 2 {
				t.Fatalf("incorrect evidence: %s", data)
			}
			if len(got.OtherSkips) != 1 || got.OtherSkips[0] != "TestPromotion_CrossRegistry" {
				t.Fatalf("lost skip before endpoint selection: %s", data)
			}
			if tc.second == skipped && (len(got.Skipped) != 1 || got.Skipped[0] != "TestGate/forgejo/enforce") {
				t.Fatalf("missing declared skip: %s", data)
			}
			if !tc.accepted && (len(got.Unmet) != 1 || got.Unmet[0] != "TestGate/forgejo/enforce") {
				t.Fatalf("incorrect unmet cases: %v", got.Unmet)
			}
		})
	}
}

func TestLaneEvidence(t *testing.T) {
	root := t.TempDir()
	const events = `{"Action":"output","Output":"sensitive log"}{"Action":"attr","Test":"TestRelease","Key":"live-case","Value":"gitlab"}{"Action":"pass","Test":"TestRelease/gitlab"}`
	for _, end := range []string{"fail", "pass"} {
		err := record(strings.NewReader(events+`{"Action":"`+end+`"}`), io.Discard, root, "TestRelease/gitlab")
		if (err == nil) != (end == "pass") {
			t.Fatalf("%s: %v", end, err)
		}
	}
	files, err := filepath.Glob(filepath.Join(root, "lane-*", "verdict.json"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected separate verdicts: %v %v", files, err)
	}
	var accepted int
	for _, file := range files {
		dir := filepath.Dir(file)
		for path, mode := range map[string]os.FileMode{dir: 0o700, file: 0o600, filepath.Join(dir, "run.log"): 0o600} {
			if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != mode {
				t.Fatalf("expected private evidence %s: %v %v", path, info, err)
			}
		}
		log, err := os.ReadFile(filepath.Join(dir, "run.log"))
		if err != nil || string(log) != "sensitive log" {
			t.Fatalf("incorrect paired output: %q %v", log, err)
		}
		data, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(data), "sensitive") || !strings.Contains(string(data), "TestRelease/gitlab") {
			t.Fatalf("invalid evidence: %v", err)
		}
		if strings.Contains(string(data), `"accepted": true`) {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatal("expected exactly one accepted lane")
	}
}
