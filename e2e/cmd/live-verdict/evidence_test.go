// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func checkLog(t *testing.T, root, want string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "lane-*", "run.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one log: %v %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || string(data) != want {
		t.Fatalf("unexpected run.log: %q %v", data, err)
	}
}

const gateEvents = `{"Action":"attr","Test":"TestGate","Key":"live-case","Value":"gitlab"}
{"Action":"pass","Test":"TestGate/gitlab"}{"Action":"pass"}`

func TestUnplannedOutput(t *testing.T) {
	const stream = `{"Action":"output","Output":"console only"}` + gateEvents
	var console strings.Builder
	if err := record(strings.NewReader(stream), &console, ""); err != nil || !strings.HasPrefix(console.String(), "console only") {
		t.Fatalf("exploratory output: %q %v", console.String(), err)
	}
	root := t.TempDir()
	if err := record(strings.NewReader(stream), io.Discard, root); !errors.Is(err, errMissingPlan) {
		t.Fatalf("expected missing plan: %v", err)
	}
	logs, err := filepath.Glob(filepath.Join(root, "lane-*", "run.log"))
	if err != nil || len(logs) != 0 || readVerdict(t, root).Accepted {
		t.Fatalf("unexpected unplanned evidence: %v %v", logs, err)
	}
}

func TestBrokenConsoleStillRecordsOutput(t *testing.T) {
	if os.Getenv("FORGE_CI_STDIN_FIXTURE") == "closed-pipe" {
		os.Args = []string{"live-verdict"}
		main()

		return
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const stream = `{"Action":"output","Output":"first\n"}{"Action":"build-output","Output":"compiler"}
{"Action":"output","Output":"last\n","Value":"metadata"}`
	// A real fd 1 with no reader triggers SIGPIPE, unlike an io.Pipe.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestBrokenConsoleStillRecordsOutput$")
	cmd.Env = []string{"FORGE_CI_STDIN_FIXTURE=closed-pipe", "FORGE_CI_E2E_EVIDENCE_DIR=" + root,
		"FORGE_CI_E2E_REQUIRED_TESTS=TestGate/gitlab"}
	cmd.Stdin = strings.NewReader(stream + gateEvents)
	cmd.Stdout = writer
	var exit *exec.ExitError
	if err = cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected rejected exit, got %v", err)
	}
	checkLog(t, root, "first\nlast\n")
	if got := readVerdict(t, root); got.Accepted || len(got.Passed) != 1 {
		t.Fatalf("unexpected verdict: %+v", got)
	}
}

func TestEvidenceRootMatchesRecount(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "batch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	required := []string{"TestGate/gitlab"}
	for _, suffix := range []string{"/alias", "/alias/batch", "/batch/../batch"} {
		dir := root + suffix
		if err := checkPlan("TestGate", dir, required); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("plan accepted invalid root %q: %v", suffix, err)
		}
		if err := record(strings.NewReader(gateEvents), io.Discard, dir, required...); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("stdin did not reject invalid root %q: %v", suffix, err)
		}
		if files, err := filepath.Glob(filepath.Join(dir, "lane-*")); err != nil || len(files) != 0 {
			t.Fatalf("unexpected evidence for %q: %v %v", suffix, files, err)
		}
	}
}

func TestBadLogRejectsPassingLane(t *testing.T) {
	for _, mode := range []string{"empty", "removed", "replaced", "closed"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			e, err := openEvidence(root, []string{"TestGate/gitlab"})
			if err != nil {
				t.Fatal(err)
			}
			defer e.close()
			if mode != "empty" {
				e.appendOutput("start")
			}
			switch mode {
			case "removed", "replaced":
				if err = e.dir.Remove("run.log"); err != nil {
					t.Fatal(err)
				}
				if mode == "replaced" {
					if err = e.dir.WriteFile("run.log", []byte("other"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			case "closed":
				if err = e.log.Close(); err != nil {
					t.Fatal(err)
				}
			}
			stream := gateEvents
			if mode == "closed" {
				stream = `{"Action":"output","Output":"cleanup"}` + stream
			}
			var console strings.Builder
			summary, err := collect(strings.NewReader(stream), &console, e)
			if err = summary.complete(&console, e, []string{"TestGate/gitlab"}, err); err == nil {
				t.Fatal("accepted bad log")
			}
			if mode == "closed" && !strings.HasPrefix(console.String(), "cleanup") {
				t.Fatal("log failure suppressed console output")
			}
			if got := readVerdict(t, root); got.Accepted || !got.PackagePassed || len(got.Passed) != 1 {
				t.Fatalf("lost package result or accepted bad log: %+v", got)
			}
		})
	}
}
