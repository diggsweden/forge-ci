// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"syscall"
)

// flock opens the lock file at path, creating it, and takes its lock
// without waiting: shared or exclusive. It reports held when another holds
// a lock that excludes it. The lock lasts until the file is closed, or the
// process ends; the file is never unlinked, and is not inherited.
func flock(path string, shared bool) (*os.File, bool, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600) //nolint:gosec // G304,G703: a live lock under XDG_STATE_HOME, by a matched name.
	if err != nil {
		return nil, false, err
	}

	how := syscall.LOCK_EX
	if shared {
		how = syscall.LOCK_SH
	}

	if err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB); err != nil {
		_ = file.Close()

		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}

		return nil, false, err
	}

	return file, false, nil
}
