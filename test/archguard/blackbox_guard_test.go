// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package archguard

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// Nested modules still share the engine's import prefix. Check every build
// tag, including live-only tests that root go test ./... never compiles.
func TestAcceptanceModulesDoNotImportEngineInternals(t *testing.T) {
	t.Parallel()

	const engine = "github.com/diggsweden/forge-ci/internal"

	for _, module := range []string{"blackbox", "e2e"} {
		err := filepath.WalkDir(filepath.Join(reporoot.Path(t), module), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}

			for _, spec := range file.Imports {
				name, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}

				if name == engine || strings.HasPrefix(name, engine+"/") {
					t.Errorf("%s imports %s; exercise the public interface instead", path, name)
				}
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
