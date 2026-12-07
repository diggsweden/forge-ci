// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	urfavecli "github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli"
	"github.com/diggsweden/forge-ci/internal/runcontext"
	"github.com/diggsweden/forge-ci/internal/testutil/isolatedenv"
)

// preparedReleaseTagCommands are the commands that act on the release
// prepare created: they check, sign, promote or publish it. Each takes --tag
// from the release tag alone. A release job runs for the release request, so
// the run's ref name is the request tag, never the final one, and a ref-name
// fallback could only ever supply the wrong tag.
//
// The commands that check the run's own tag (validate tag *, validate
// prerequisites, report status prerequisites) and plan release, which runs
// before prepare, keep the ref-name fallback of runcontext.Tag().
func preparedReleaseTagCommands() []string {
	return []string{
		"forge-ci container ledger validate",
		"forge-ci container release-images cleanup",
		"forge-ci container release-images import",
		"forge-ci container release-images promote",
		"forge-ci container release-images rollback",
		"forge-ci container release-images sign",
		"forge-ci release attachments upload",
		"forge-ci release publish",
		"forge-ci release sign-publish-context",
		"forge-ci validate published",
		"forge-ci validate release-request",
		"forge-ci validate release-tag",
	}
}

// TestPreparedReleaseCommands_TakeTagWithoutRefNameFallback holds the list
// above and the command tree to each other: every listed command reads --tag
// from runcontext.ReleaseTag() exactly, and every flag bound to that chain is
// listed, so the list is the complete set of commands without the fallback.
func TestPreparedReleaseCommands_TakeTagWithoutRefNameFallback(t *testing.T) {
	t.Parallel()

	want := runcontext.ReleaseTag().Keys()
	for _, key := range runcontext.RefName().Keys() {
		require.NotContains(t, want, key, "the release tag chain must not read a ref name")
	}

	bound := map[string]bool{}

	var walk func(path string, cmd *urfavecli.Command)

	walk = func(path string, cmd *urfavecli.Command) {
		for _, flag := range cmd.Flags {
			if slices.Equal(envKeysOf(t, flag), want) {
				require.Equal(t, "tag", flagName(flag), "%s binds the release tag chain", path)
				bound[path] = true
			}
		}

		for _, sub := range cmd.Commands {
			walk(path+" "+sub.Name, sub)
		}
	}

	walk("forge-ci", cli.New(cli.BuildInfo{Version: "dev"}))

	got := slices.Sorted(func(yield func(string) bool) {
		for path := range bound {
			if !yield(path) {
				return
			}
		}
	})
	require.Equal(t, preparedReleaseTagCommands(), got)
}

// TestPreparedReleaseCommands_RefuseAMissingTagDespiteRefName runs commands
// of the list with every ref-name variable set to a valid final tag and no
// --tag: each refuses, naming the tag, instead of acting on the run's ref.
func TestPreparedReleaseCommands_RefuseAMissingTagDespiteRefName(t *testing.T) {
	isolatedenv.Isolate(t)

	for _, key := range runcontext.RefName().Keys() {
		t.Setenv(key, "v1.2.3")
	}

	envFile := filepath.Join(t.TempDir(), "env")

	for _, testCase := range []struct {
		args []string
		want string
	}{
		{[]string{"validate", "release-tag", "--release-sha", strings.Repeat("a", 40)}, "release-sha and tag are required"},
		{[]string{"validate", "published", "--repository", "owner/app"}, `Required flag "tag" not set`},
		{[]string{"release", "publish", "--repository", "owner/app"}, `Required flag "tag" not set`},
		{[]string{"release", "sign-publish-context", "--release-sha", strings.Repeat("a", 40), "--env-file", envFile}, `Required flag "tag" not set`},
	} {
		t.Run(strings.Join(testCase.args[:2], " "), func(t *testing.T) {
			err := cli.New(cli.BuildInfo{Version: "dev"}).Run(t.Context(), append([]string{"forge-ci"}, testCase.args...))
			require.ErrorContains(t, err, testCase.want)
		})
	}
}
