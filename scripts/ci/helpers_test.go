// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package ci

import (
	"os"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
)

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()

	mockbinary.WriteExecutable(t, path, []byte(body))
}

// writeScript writes a script the code under test runs as `bash <file>`: it is
// read, never executed itself, so it needs no fork protection.
func writeScript(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}
