// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"os"
)

const createExclusive = os.O_WRONLY | os.O_CREATE | os.O_EXCL

var errInvalidLog = errors.New("expected a nonempty private run.log matching the test output")

type laneEvidence struct {
	dir  *os.Root
	log  *os.File
	size int64
	err  error
}

func makeEvidenceDir(root, prefix string) (string, error) {
	abs, err := checkedEvidenceRoot(root)
	if err != nil {
		return "", err
	}

	return os.MkdirTemp(abs, prefix)
}

func openEvidence(root string, required []string) (*laneEvidence, error) {
	if root == "" {
		return &laneEvidence{}, nil
	}
	path, err := makeEvidenceDir(root, "lane-")
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	// The stdin consumer can record a rejected verdict without a plan.
	// Only a planned invocation opts in to retaining test output.
	if len(required) == 0 {
		return &laneEvidence{dir: dir}, nil
	}
	log, err := dir.OpenFile("run.log", createExclusive, 0o600)
	if err != nil {
		_ = dir.Close()

		return nil, err
	}

	return &laneEvidence{dir: dir, log: log}, nil
}

func (e *laneEvidence) close() {
	if e.dir != nil {
		_ = e.dir.Close()
	}
}

func (e *laneEvidence) appendOutput(text string) {
	if e.log != nil && e.err == nil {
		n, err := e.log.WriteString(text)
		e.size += int64(n)
		e.err = err
	}
}

// Check the actual sibling before publishing a verdict. A successful write
// to an unlinked file would otherwise leave an accepted lane without a log.
func (e *laneEvidence) finishLog() error {
	written, statErr := e.log.Stat()
	if err := errors.Join(e.err, statErr, e.log.Close()); err != nil {
		return err
	}
	info, err := e.dir.Lstat("run.log")
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(written, info) || info.Mode().Perm() != 0o600 ||
		e.size == 0 || info.Size() != e.size {
		return errInvalidLog
	}

	return nil
}
