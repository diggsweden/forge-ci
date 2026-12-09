// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package docs ships the user-facing documentation pages inside the
// forge-ci binary, so `forge-ci docs <page>` can print them on a machine
// with no network, or with no access to github.com.
//
// Only pages for people who adopt and run Forge CI are embedded. Maintainer
// pages (development, live runs, design policy, ADRs) stay in the
// repository. TestDocs_EmbeddedPagesMatchList in this package keeps the list and
// the go:embed directive in step.
//
// CI engine layer builds (`scripts/ci/engine-binary.sh`) pass `-tags noembeddocs`
// so Markdown documentation edits do not alter the engine binary's SHA-256 hash.
package docs

import (
	"io/fs"
	"strings"
)

// Page returns one embedded page by name, with or without the .md suffix.
func Page(name string) (string, bool) {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".md")
	if name == "" || strings.ContainsAny(name, "/\\") {
		return "", false
	}

	body, err := fs.ReadFile(files, name+".md")
	if err != nil {
		return "", false
	}

	return string(body), true
}

// Title returns a page's first "# " heading, or its name when it has none.
func Title(name string) string {
	body, ok := Page(name)
	if !ok {
		return name
	}

	for line := range strings.SplitSeq(body, "\n") {
		if title, found := strings.CutPrefix(line, "# "); found {
			return strings.ReplaceAll(strings.TrimSpace(title), "`", "")
		}
	}

	return name
}
