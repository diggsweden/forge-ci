// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"maps"
	"testing"
)

func TestReleaseMetadata_ForgejoOutputRouting(t *testing.T) {
	t.Parallel()

	want := map[string]string{"version": "v1.2.3", "version-no-v": "1.2.3", "project-name": "example"}
	for _, tc := range []struct {
		name   string
		native bool
	}{
		{"native_preferred", true},
		{"alias_only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			alias := ghaOutputFile(t)
			env := map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true", "GITHUB_OUTPUT": alias}
			target := alias
			if tc.native {
				target = ghaOutputFile(t)
				env["FORGEJO_OUTPUT"] = target
			}

			_, stderr, code := run(t, runOpts{dir: t.TempDir(), env: env},
				"release", "resolve-metadata", "--tag", "v1.2.3", "--repository", "fixture/example")
			if code != 0 {
				t.Fatalf("resolve-metadata exited %d: %s", code, stderr)
			}
			if got := parseGHAOutputs(t, target); !maps.Equal(got, want) {
				t.Errorf("outputs = %v, want %v", got, want)
			}
			if tc.native && readFile(t, alias) != "" {
				t.Error("wrote to GITHUB_OUTPUT despite a distinct FORGEJO_OUTPUT")
			}
		})
	}
}
