// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
)

// supervisor owns the launcher's answer to SIGINT and SIGTERM.
//
// Until the suite runs, a signal ends the launcher as it would a shell
// script: after the command in the foreground, if one runs, with the
// cleanup and the status 128+signal. Once the suite runs (trap), a signal
// is recorded and sent on to the suite process as SIGTERM, and the run
// goes on to record what it has: the suite's cleanup-aware handling ends it.
type supervisor struct {
	mu          sync.Mutex
	cleanups    []func()
	trapped     bool
	interrupted bool
	busy        bool
	pending     syscall.Signal
	suite       *os.Process
	exit        func(int)
	// signals and pipe are the channels the supervisor is notified on.
	signals, pipe chan os.Signal
}

func newSupervisor(cleanup func()) *supervisor {
	sv := &supervisor{cleanups: []func(){cleanup}, exit: os.Exit, signals: make(chan os.Signal, 4), pipe: make(chan os.Signal, 1)}

	signal.Notify(sv.signals, os.Interrupt, syscall.SIGTERM)
	// A log reader gone must fail a write, not end the launcher.
	signal.Notify(sv.pipe, syscall.SIGPIPE)

	go func() {
		for received := range sv.signals {
			if sig, ok := received.(syscall.Signal); ok {
				sv.signal(sig)
			}
		}
	}()

	return sv
}

// stop ends the supervisor's notifications, as launch ends: a launcher
// called in-process leaves no handler behind.
func (sv *supervisor) stop() {
	signal.Stop(sv.signals)
	signal.Stop(sv.pipe)
	close(sv.signals)
}

// onCleanup adds a cleanup, run before the ones already added.
func (sv *supervisor) onCleanup(cleanup func()) {
	sv.mu.Lock()
	defer sv.mu.Unlock()

	sv.cleanups = append([]func(){cleanup}, sv.cleanups...)
}

// cleanup runs the cleanups once.
func (sv *supervisor) cleanup() {
	sv.mu.Lock()
	cleanups := sv.cleanups
	sv.cleanups = nil
	sv.mu.Unlock()

	for _, cleanup := range cleanups {
		cleanup()
	}
}

func (sv *supervisor) signal(sig syscall.Signal) {
	sv.mu.Lock()

	if sv.trapped {
		sv.interrupted = true
		if sv.suite != nil {
			_ = sv.suite.Signal(syscall.SIGTERM)
		}

		sv.mu.Unlock()

		return
	}

	sv.pending = sig
	busy := sv.busy
	sv.mu.Unlock()

	if !busy {
		sv.end()
	}
}

// end cleans up and ends the launcher for the pending signal.
func (sv *supervisor) end() {
	sv.mu.Lock()
	sig := sv.pending
	sv.mu.Unlock()

	sv.cleanup()
	sv.exit(128 + int(sig))
}

// trap starts the suite phase: a signal from now on interrupts the run.
func (sv *supervisor) trap() {
	sv.mu.Lock()
	defer sv.mu.Unlock()

	sv.trapped = true
}

// isInterrupted reports whether a signal interrupted the suite phase.
func (sv *supervisor) isInterrupted() bool {
	sv.mu.Lock()
	defer sv.mu.Unlock()

	return sv.interrupted
}

// foreground runs command to its end. Before the suite phase a signal that
// arrives meanwhile ends the launcher once the command has ended.
func (sv *supervisor) foreground(command *exec.Cmd) error {
	sv.mu.Lock()
	sv.busy = true
	sv.mu.Unlock()

	err := command.Run()

	sv.mu.Lock()
	sv.busy = false
	pending := sv.pending != 0 && !sv.trapped
	sv.mu.Unlock()

	if pending {
		sv.end()
	}

	return err
}

// runSuite starts command as the suite process, the one a signal is sent
// on to, and returns its status as a shell's wait would.
func (sv *supervisor) runSuite(command *exec.Cmd) int {
	sv.mu.Lock()

	err := command.Start()
	if err == nil {
		sv.suite = command.Process
	}
	sv.mu.Unlock()

	if err != nil {
		return startStatus(err)
	}

	err = command.Wait()

	sv.mu.Lock()
	sv.suite = nil
	sv.mu.Unlock()

	return exitStatus(err)
}

// exitStatus is the status a shell reports for a command that ended with
// err: its exit code, or 128 and the signal that ended it.
func exitStatus(err error) int {
	if err == nil {
		return 0
	}

	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return startStatus(err)
	}

	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}

	return exit.ExitCode()
}

// startStatus is the shell's status for a command it could not run: 127
// when there is no such file, else 126.
func startStatus(err error) int {
	if errors.Is(err, os.ErrNotExist) {
		return 127
	}

	return 126
}
