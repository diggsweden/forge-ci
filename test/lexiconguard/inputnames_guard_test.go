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

// retiredInputs maps an input or secret name that is retired to the name of
// the same concept, the glossary of docs/components.md ("Input names"). A
// name ending in "-" retires every name it starts.
var retiredInputs = map[string]string{
	"registry-user":                        "registry-username",
	"parent-registry-user":                 "parent-registry-username",
	"container-registry-user":              "registry-username",
	"container-registry-password":          "registry-password",
	"artifact-job-image-":                  "runtime-image-<family>",
	"canonical-artifact-id":                "canonical-delivery-json",
	"canonical-artifact-name":              "canonical-delivery-json",
	"canonical-producer-run-id":            "canonical-delivery-json",
	"canonical-producer-run-attempt":       "canonical-delivery-json",
	"canonical-producer-engine-repository": "canonical-delivery-json",
	"canonical-producer-engine-commit":     "canonical-delivery-json",
	"canonical-producer-result":            "canonical-delivery-json",
	"forge-ci-binary-ref":                  "none: the uses: line pins the engine",
	"engine-sha":                           "forge-ci-sha",
}

// npmPublishers take the npm token, which is not a registry password.
var npmPublishers = map[string]bool{
	".github/workflows/publish-snapshot-npm.yml":          true,
	".github/workflows/release-snapshot-publish-stage.yml": true,
}

// TestInputNames_AreTheGlossaryNames: no workflow, action or component
// declares an input or secret under a retired name, and the glossary names
// every current name the guard points to.
func TestInputNames_AreTheGlossaryNames(t *testing.T) {
	t.Parallel()

	declared := 0

	for _, dir := range []string{".github/workflows", ".forgejo/workflows", ".github/actions", ".forgejo/actions", "templates"} {
		for _, path := range surfaceFiles(t, dir) {
			for _, name := range declaredNames(t, path) {
				declared++

				if retired, current := retiredName(name); retired {
					t.Errorf("%s declares %s, a retired name; use %s (docs/components.md, Input names)", path, name, current)
				}

				if name == "registry-password" && npmPublishers[path] {
					t.Errorf("%s declares registry-password for an npm token; use npm-token", path)
				}
			}
		}
	}

	require.Greater(t, declared, 500, "the guard found too few declared names; did the layout change?")

	glossary := string(reporoot.ReadFile(t, "docs/components.md"))
	for name, current := range retiredInputs {
		require.Containsf(t, glossary, "`"+name, "docs/components.md lists no retired name %s", name)

		if !strings.Contains(current, " ") {
			require.Containsf(t, glossary, "`"+current+"`", "docs/components.md lists no current name %s", current)
		}
	}
}

func retiredName(name string) (bool, string) {
	for retired, current := range retiredInputs {
		if name == retired || (strings.HasSuffix(retired, "-") && strings.HasPrefix(name, retired)) {
			return true, current
		}
	}

	return false, ""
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
