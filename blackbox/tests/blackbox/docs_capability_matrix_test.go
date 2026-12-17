// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"maps"
	"regexp"
	"strings"
	"testing"
)

// Compare the manual shipped by the candidate, not the grading checkout's
// manual. The independent expectations in doctor_test.go still apply.
func publishedCapabilities(t *testing.T) map[string]map[string]any {
	t.Helper()
	page, stderr, code := run(t, runOpts{dir: t.TempDir()}, "docs", "providers")
	if code != 0 {
		t.Fatalf("docs providers: exit %d: %s", code, stderr)
	}
	table := capabilityTable(page)
	if table == nil {
		t.Fatal("docs providers: expected one well-formed table under ## Capability matrix")
	}

	return table
}

// Only this section's single, contiguous Markdown table is authoritative.
func capabilityTable(page string) map[string]map[string]any {
	const heading = "\n## Capability matrix\n"
	page = "\n" + strings.ReplaceAll(page, "\r\n", "\n")
	if strings.Count(page, heading) != 1 {
		return nil
	}
	_, section, _ := strings.Cut(page, heading)
	section, _, _ = strings.Cut(section, "\n## ")
	var rows [][]string
	ended := false
	for line := range strings.SplitSeq(section, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			ended = len(rows) > 0

			continue
		}
		if ended || len(line) < 2 || !strings.HasSuffix(line, "|") {
			return nil
		}
		cells := strings.Split(line[1:len(line)-1], "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		rows = append(rows, cells)
	}

	return capabilityClaims(rows)
}

func capabilityClaims(rows [][]string) map[string]map[string]any {
	keys := map[string]string{
		"SARIF / Code Scanning upload":                         "sarif_upload",
		"SLSA build-provenance attestation API":                "attestation",
		"Release asset upload":                                 "release_assets",
		"Run artifact upload/download":                         "run_artifacts",
		"Keyless OIDC signing (public Fulcio, no extra flags)": "keyless_oidc",
		"Keyless OIDC signing against your own Fulcio":         "mints_oidc_token",
		"Container tag deletion (package/registry API)":        "container_tag_deletion",
		"Container tag listing (package/registry API)":         "container_package_listing",
	}
	if len(rows) < 2 || len(rows[0]) < 2 || rows[0][0] != "Capability" || len(rows[1]) != len(rows[0]) {
		return nil
	}
	divider := regexp.MustCompile(`^:?-+:?$`)
	for _, cell := range rows[1] {
		if !divider.MatchString(cell) {
			return nil
		}
	}
	table := make(map[string]map[string]any)
	for _, forge := range rows[0][1:] {
		if forge == "" || table[forge] != nil {
			return nil
		}
		table[forge] = make(map[string]any)
	}
	for _, row := range rows[2:] {
		key := keys[row[0]]
		if len(row) != len(rows[0]) || key == "" {
			return nil
		}
		delete(keys, row[0])
		for i, cell := range row[1:] {
			if cell != "✅" && cell != "❌" {
				return nil
			}
			table[rows[0][i+1]][key] = cell == "✅"
		}
	}

	return table
}

func TestDocs_CapabilityMatrix(t *testing.T) {
	t.Parallel()
	table := publishedCapabilities(t)
	for _, forge := range []string{"github", "gitlab", "forgejo", "local"} {
		report := doctorReport(t, t.TempDir(), forge)
		env, _ := report["environment"].(map[string]any)
		caps, _ := env["capabilities"].(map[string]any)
		if env["forge_api"] != forge || len(caps) == 0 || !maps.Equal(table[forge], caps) {
			t.Errorf("%s: docs providers reports %v, doctor reports %v", forge, table[forge], caps)
		}
		delete(table, forge)
	}
	if len(table) != 0 {
		t.Errorf("unexpected provider columns: %v", table)
	}
}

func TestDocs_CapabilityTableScope(t *testing.T) {
	t.Parallel()
	const matrix = `## Capability matrix

| Capability | github | local |
|---|:---:|:---:|
| Release asset upload | ✅ | ❌ |
| Run artifact upload/download | ✅ | ❌ |
`
	const unrelated = "| Other | Table |\n|---|---|\n"
	table := capabilityTable(unrelated + matrix + "## Other\n" + unrelated)
	if table["github"]["release_assets"] != true || table["local"]["run_artifacts"] != false {
		t.Fatalf("wrong capability section: %v", table)
	}
	for name, page := range map[string]string{
		"duplicate row":    strings.Replace(matrix, "Release asset upload", "Run artifact upload/download", 1),
		"duplicate column": strings.Replace(matrix, "local", "github", 1),
		"short row":        strings.Replace(matrix, "✅ | ❌", "✅", 1),
		"invalid claim":    strings.Replace(matrix, "✅", "?", 1),
		"second table":     matrix + "\n" + unrelated,
		"wrong section":    strings.Replace(matrix, "## Capability matrix", "## Other", 1),
		"wrong header":     strings.Replace(matrix, "| Capability |", "| Feature |", 1),
	} {
		if capabilityTable(page) != nil {
			t.Errorf("accepted %s", name)
		}
	}
}
