// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"io"
	"os"

	"github.com/diggsweden/forge-ci/test/live/internal/livetest"
)

// runLog is the run's logger: what is written to its pipe, the suites'
// output and the launcher's records alike, is appended to the log and
// shown, each line redacted by credential shape (livetest.RedactLog),
// because the log is written before any scenario runs and cannot know the
// values. The logger lives through an interrupt of the run, so cleanup
// failures reach the durable evidence; it ends when its pipe is closed.
type runLog struct {
	pipe   *os.File
	done   chan error
	status int
}

// openLog starts a logger that appends to path and copies to shown.
func openLog(path string, shown io.Writer) (*runLog, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // The run's own log.
	if err != nil {
		return nil, err
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		_ = file.Close()

		return nil, err
	}

	log := &runLog{pipe: writer, done: make(chan error, 1)}

	go func() {
		err := livetest.RedactLog(io.MultiWriter(file, &display{shown: shown}), reader)
		if err != nil {
			// A logger that cannot write lets no writer wait on it.
			_, _ = io.Copy(io.Discard, reader)
		}

		_ = reader.Close()

		if closeErr := file.Close(); err == nil {
			err = closeErr
		}

		log.done <- err
	}()

	return log, nil
}

// Write records p in the log.
func (log *runLog) Write(p []byte) (int, error) { return log.pipe.Write(p) }

// close ends the logger and waits for it, so the log on disk is whole, and
// returns the logger's status: 2 when it failed, else what it had.
func (log *runLog) close() int {
	_ = log.pipe.Close()

	if err := <-log.done; err != nil {
		log.status = 2
	}

	return log.status
}

// display shows the log until a write to it fails, then shows nothing: a
// display reader gone must not stop the log on disk.
type display struct {
	shown io.Writer
	gone  bool
}

func (d *display) Write(p []byte) (int, error) {
	if !d.gone {
		_, err := d.shown.Write(p)
		d.gone = err != nil
	}

	return len(p), nil
}
