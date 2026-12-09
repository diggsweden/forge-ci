// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build noembeddocs

package docs

import "testing"

func TestDocs_SlimBuildEmbedsNoPages(t *testing.T) {
	t.Parallel()

	if len(Pages) != 0 {
		t.Fatalf("Pages = %v, want empty under noembeddocs", Pages)
	}

	if _, ok := Page("README"); ok {
		t.Fatal("Page(README) succeeded under noembeddocs")
	}
}
