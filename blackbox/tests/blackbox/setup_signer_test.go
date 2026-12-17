// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupSigner_OnlyEnrolsLiteralPrincipals(t *testing.T) {
	t.Parallel()

	key := bootstrapSSHKey(t)
	for _, state := range []string{"absent", "existing"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".forge-ci", "allowed_signers")
			enrol := func(principal string) (string, int) {
				t.Helper()
				_, stderr, code := run(t, runOpts{dir: root}, "setup", "signer",
					"--principal", principal, "--public-key", key.public)

				return stderr, code
			}

			var before string
			if state == "existing" {
				const bot = "release-bot@example.org"
				if stderr, code := enrol(bot); code != 0 {
					t.Fatalf("setup signer: exit %d: %s", code, stderr)
				}
				before = readFile(t, path)
				pub := strings.Fields(readFile(t, key.public))
				assertContains(t, "literal signer entry", "\n"+before, "\n"+bot+" "+pub[0]+" "+pub[1]+"\n")
			}

			for _, principal := range []string{"*", "*@example.org", "${{ vars.BOT_EMAIL }}", "a@example.org,b@example.org"} {
				stderr, code := enrol(principal)
				if code != exitUsage {
					t.Errorf("setup signer --principal %q: exit %d, want %d: %s", principal, code, exitUsage, stderr)
				}
				assertContains(t, "principal refusal", stderr, "must be one email address or name")
				if state == "absent" {
					if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("after refusing %q, expected no allowed_signers: %v", principal, err)
					}
				} else if readFile(t, path) != before {
					t.Fatalf("refusing %q changed allowed_signers", principal)
				}
			}
		})
	}
}
