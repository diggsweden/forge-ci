// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package lexiconguard

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestInputNames_AreTheGlossaryNames: no workflow, action or component
// declares an input or secret under a name the glossary of docs/components.md
// ("Input names") retires. The glossary is the one list: retiring a name is
// a row there, not a change to this guard.
func TestInputNames_AreTheGlossaryNames(t *testing.T) {
	t.Parallel()

	retired := retiredInputs(t)
	require.NotEmpty(t, retired, "docs/components.md lists no retired input names; did the glossary move?")

	declared := 0

	for _, dir := range []string{".github/workflows", ".forgejo/workflows", ".github/actions", ".forgejo/actions", "templates"} {
		for _, path := range surfaceFiles(t, dir) {
			for _, name := range declaredNames(t, path) {
				declared++

				if current, ok := retiredName(retired, name); ok {
					t.Errorf("%s declares %s, a retired name; use %s (docs/components.md, Input names)", path, name, current)
				}
			}
		}
	}

	require.Greater(t, declared, 500, "the guard found too few declared names; did the layout change?")
}

// retiredInputs reads the glossary table: each retired name, in backticks in
// the third column, maps to the row's current names. A name ending in
// "<family>" retires every name it starts. Names in capitals are variables,
// not inputs.
func retiredInputs(t *testing.T) map[string]string {
	t.Helper()

	glossary := string(reporoot.ReadFile(t, "docs/components.md"))
	_, section, found := strings.Cut(glossary, "### Input names\n")
	require.True(t, found, "docs/components.md has no Input names section")

	section, _, _ = strings.Cut(section, "\n### ")
	retired := map[string]string{}

	for line := range strings.Lines(section) {
		cells := strings.Split(strings.TrimSpace(line), "|")
		if len(cells) != 5 || !strings.Contains(cells[3], "`") {
			continue
		}

		current := strings.TrimSpace(cells[2])

		for i, part := range strings.Split(cells[3], "`") {
			if i%2 == 1 && strings.ToUpper(part) != part {
				retired[strings.TrimSuffix(part, "<family>")] = current
			}
		}
	}

	return retired
}

func retiredName(retired map[string]string, name string) (string, bool) {
	for old, current := range retired {
		if name == old || (strings.HasSuffix(old, "-") && strings.HasPrefix(name, old)) {
			return current, true
		}
	}

	return "", false
}

// surfaceFiles lists the YAML files of a consumer-facing directory, one
// level of action directories deep.
func surfaceFiles(t *testing.T, dir string) []string {
	t.Helper()

	var files []string

	for _, entry := range reporoot.ReadDir(t, dir) {
		switch {
		case entry.IsDir():
			for _, inner := range reporoot.ReadDir(t, dir+"/"+entry.Name()) {
				if inner.Name() == "action.yml" {
					files = append(files, dir+"/"+entry.Name()+"/action.yml")
				}
			}
		case filepath.Ext(entry.Name()) == ".yml":
			files = append(files, dir+"/"+entry.Name())
		}
	}

	return files
}

// declaredNames reads the input and secret names a file declares: the
// workflow_call inputs and secrets of a workflow, the inputs of an action,
// the spec inputs of a GitLab component.
func declaredNames(t *testing.T, path string) []string {
	t.Helper()

	var names []string

	decoder := yaml.NewDecoder(bytes.NewReader(reporoot.ReadFile(t, path)))

	for {
		var document map[string]any

		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err, path)

		var maps []any

		if on, ok := document["on"].(map[string]any); ok {
			if call, ok := on["workflow_call"].(map[string]any); ok {
				maps = append(maps, call["inputs"], call["secrets"])
			}
		}

		if spec, ok := document["spec"].(map[string]any); ok {
			maps = append(maps, spec["inputs"])
		}

		if _, action := document["runs"]; action {
			maps = append(maps, document["inputs"])
		}

		for _, block := range maps {
			if declared, ok := block.(map[string]any); ok {
				for name := range declared {
					names = append(names, name)
				}
			}
		}
	}

	return names
}
