// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// applyOverlays writes relative-path files into root using os.Root so overlay
// paths can never escape the temporary fixture directory.
func applyOverlays(rootDir string, overlays map[string]string) error {
	if len(overlays) == 0 {
		return nil
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open overlay root: %w", err)
	}
	defer func() { _ = root.Close() }()

	for rel, content := range overlays {
		clean := filepath.Clean(rel)
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
			return fmt.Errorf("overlay path %q must be relative inside fixture: %w", rel, ErrMissingInput)
		}

		if dir := filepath.Dir(clean); dir != "." {
			if mkErr := root.MkdirAll(dir, 0o750); mkErr != nil {
				return fmt.Errorf("mkdir overlay dir %s: %w", dir, mkErr)
			}
		}

		if writeErr := root.WriteFile(clean, []byte(content), 0o600); writeErr != nil {
			return fmt.Errorf("write overlay %s: %w", clean, writeErr)
		}
	}

	return nil
}
