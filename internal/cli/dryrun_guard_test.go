// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli_test

import (
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	internalcli "github.com/diggsweden/forge-ci/internal/cli"
	"github.com/diggsweden/forge-ci/internal/cli/dryrun"
)

// keyTeardown names the cleanup verbs that remove a key this run imported
// from the runner, not anything published: there is nothing to preview.
var keyTeardown = map[string]bool{
	"forge-ci release gpg cleanup": true,
	"forge-ci release ssh cleanup": true,
}

// deletesFirst reports whether a command's main effect is deleting
// published things, by its verb.
func deletesFirst(path, name string) bool {
	if keyTeardown[path] {
		return false
	}

	switch name {
	case "cleanup", "rollback", "prune":
		return true
	}

	return strings.HasSuffix(name, "retention")
}

// One way to preview: a command that deletes first previews unless told
// --dry-run=false, every other --dry-run is off by default, and a check that
// changes nothing is --dry-run, not a flag of its own.
func TestDryRun_DeletingVerbsPreviewByDefault(t *testing.T) {
	t.Parallel()

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		var preview *cli.BoolFlag

		for _, flag := range cmd.Flags {
			if flag.Names()[0] == "validate-only" {
				t.Errorf("%s --validate-only: a check that changes nothing is --%s", path, dryrun.FlagName)
			}

			if flag.Names()[0] != dryrun.FlagName {
				continue
			}

			boolFlag, ok := flag.(*cli.BoolFlag)
			if !ok {
				t.Errorf("%s --%s is not a boolean flag; take it from the dryrun package", path, dryrun.FlagName)

				continue
			}

			preview = boolFlag
		}

		if len(cmd.Commands) == 0 {
			switch deleting := deletesFirst(path, cmd.Name); {
			case deleting && (preview == nil || !preview.Value):
				t.Errorf("%s deletes first and must preview by default: use dryrun.DeletionFlag", path)
			case !deleting && preview != nil && preview.Value:
				t.Errorf("%s does not delete first, so --%s must default to false: use dryrun.Flag", path, dryrun.FlagName)
			}
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+" "+sub.Name)
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}
