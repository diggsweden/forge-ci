// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package lexiconguard

import (
	"strings"
	"testing"

	urfavecli "github.com/urfave/cli/v3"

	internalcli "github.com/diggsweden/forge-ci/internal/cli"
)

// TestLexiconGuard_NoNewVerifyOrCheckSubcommands enforces ADR-0003: new
// validation/verification commands must use `validate`, not `verify-*` or
// `check-*`. Existing legacy names are not allowed to grow.
func TestLexiconGuard_NoNewVerifyOrCheckSubcommands(t *testing.T) {
	t.Parallel()

	root := internalcli.New(internalcli.BuildInfo{Version: "test"})

	var walk func(cmd *urfavecli.Command, path []string)

	walk = func(cmd *urfavecli.Command, path []string) {
		for _, sub := range cmd.Commands {
			if sub.Hidden {
				continue
			}

			full := append(append([]string(nil), path...), sub.Name)
			joined := strings.Join(full, " ")

			if strings.HasPrefix(sub.Name, "verify-") || strings.HasPrefix(sub.Name, "check-") {
				t.Errorf("visible command %q violates ADR-0003 verb lexicon: use `validate` instead of verify-*/check-*", joined)
			}

			walk(sub, full)
		}
	}

	walk(root, []string{root.Name})
}
