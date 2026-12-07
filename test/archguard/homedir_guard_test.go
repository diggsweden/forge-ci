// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// The application layer never looks up the user's home or XDG directories,
// the job's temp roots or SOURCE_DATE_EPOCH: the command resolves each one
// once and passes it in, so a test hands the app a t.TempDir or a value and
// never reaches the host's real directories or clock settings. Neither does
// it hand os.Getenv or os.LookupEnv to a resolver as a function value, nor
// call runcontext.TempRoot or os.TempDir, which would read the same names one
// step removed. Not yet covered: os.MkdirTemp and os.CreateTemp with an empty
// directory, which still read TMPDIR in the app.
func TestApp_DoesNotReadTheHomeTempRootsOrBuildEpoch(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	envKeys := map[string]bool{"HOME": true, "TMPDIR": true, "RUNNER_TEMP": true, "CI_TEMP_DIR": true, "SOURCE_DATE_EPOCH": true}
	forbidden := map[string]map[string]bool{
		"os": {"UserHomeDir": true, "UserCacheDir": true, "UserConfigDir": true, "TempDir": true},
		"github.com/diggsweden/forge-ci/internal/jobuser":    {"Home": true, "CheckHome": true},
		"github.com/diggsweden/forge-ci/internal/runcontext": {"TempRoot": true},
	}

	err := filepath.WalkDir(filepath.Join(root, "internal", "app"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}

		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}

		imports := map[string]string{}

		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)

			name := filepath.Base(importPath)
			if spec.Name != nil {
				name = spec.Name.Name
			}

			imports[name] = importPath
		}

		called := map[ast.Expr]bool{}

		ast.Inspect(file, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok && !called[selector] {
				if pkg, ok := selector.X.(*ast.Ident); ok && imports[pkg.Name] == "os" && (selector.Sel.Name == "Getenv" || selector.Sel.Name == "LookupEnv") {
					where, _ := filepath.Rel(root, fset.Position(selector.Pos()).String())
					t.Errorf("%s: os.%s as a value lets a resolver read the job environment in the app; resolve it in the command and pass it in", where, selector.Sel.Name)
				}

				return true
			}

			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}

			called[call.Fun] = true

			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}

			pkg, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}

			importPath, name := imports[pkg.Name], selector.Sel.Name
			where, _ := filepath.Rel(root, fset.Position(call.Pos()).String())

			if forbidden[importPath][name] {
				t.Errorf("%s: %s.%s reads the home or temp root in the app; resolve it in the command and pass it in", where, pkg.Name, name)
			}

			if importPath == "os" && (name == "Getenv" || name == "LookupEnv") && len(call.Args) == 1 {
				if literal, ok := call.Args[0].(*ast.BasicLit); ok && literal.Kind == token.STRING {
					key, _ := strconv.Unquote(literal.Value)
					if envKeys[key] || strings.HasPrefix(key, "XDG_") {
						t.Errorf("%s: os.%s(%q) reads the job environment in the app; resolve it in the command and pass it in", where, name, key)
					}
				}
			}

			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
