// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package baseimages

import "testing"

// A stage is all found only when no flavor is missing, none when no flavor
// was found, and some otherwise: a promotion that stopped between two tags.
func TestBaseStageFound_ClassifiesTheStage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		found, missing int
		want           BaseStageFound
	}{
		{2, 0, BaseStageFoundAll},
		{0, 2, BaseStageFoundNone},
		{1, 1, BaseStageFoundSome},
		{0, 0, BaseStageFoundAll},
	} {
		if got := baseStageFound(tc.found, tc.missing); got != tc.want {
			t.Errorf("found %d, missing %d: %s, want %s", tc.found, tc.missing, got, tc.want)
		}
	}
}
