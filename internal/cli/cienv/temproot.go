// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cienv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// TempRoot is the one place a command resolves its scratch root, to hand to
// the app: value (a --temp-dir flag, when the command has one), else the
// runner's per-job temp dir, else the OS temp dir. Only the OS fallback has
// its system aliases (such as /var on macOS) resolved, as the steps below it
// refuse links; a value the caller or the runner chose is taken as given.
func TempRoot(value string) (string, error) {
	if strings.TrimSpace(value) != "" {
		return value, nil
	}

	if dir := runcontext.TempDir().Resolve(os.Getenv); strings.TrimSpace(dir) != "" {
		return dir, nil
	}

	root, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", fmt.Errorf("resolve OS temporary directory: %w", err)
	}

	return root, nil
}
