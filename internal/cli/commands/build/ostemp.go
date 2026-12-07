// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"fmt"
	"os"
	"path/filepath"
)

// osTempRoot is the OS temp directory with its system aliases (notably /var
// on macOS) resolved once, here; the build steps below it reject every link.
func osTempRoot() (string, error) {
	root, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", fmt.Errorf("resolve OS temporary directory: %w", err)
	}

	return root, nil
}
