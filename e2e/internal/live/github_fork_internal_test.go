// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import "testing"

func TestForkCheckID(t *testing.T) {
	t.Parallel()
	repo := Repo{Owner: "org", Name: "fci-base"}
	const base = "https://api.github.com/repos/org/fci-base/check-runs/"
	if id, err := forkCheckID(repo, base+"123"); err != nil || id != 123 {
		t.Fatal(id, err)
	}
	for _, link := range []string{"123", base + "0", base + "123/annotations", "https://api.github.com/repos/org/fci-other/check-runs/123"} {
		if _, err := forkCheckID(repo, link); err == nil {
			t.Errorf("accepted unrelated check link %q", link)
		}
	}
}
