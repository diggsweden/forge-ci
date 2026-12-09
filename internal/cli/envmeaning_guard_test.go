// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	urfavecli "github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// TestEnvVar_HasOneMeaningAcrossCommands walks the command tree and fails when
// an environment variable feeds flags of more than one spelling.
//
// A job's env is ambient: every forge-ci call in the job (or step) sees it. A
// name that is the project's artifact name to one command and the transfer
// name to another hands one meaning to the other the moment both run in the
// same job. That is how `artifact download --pattern` failed with "use --name
// or --pattern" in a release job that set ARTIFACT_NAME for its project.
//
// The flag name is the meaning a reader can see, so it is what is compared,
// and there is no allowlist. A different spelling is either the same setting
// under drifted naming, which takes the one name, or a different setting,
// which must not read that environment name (give it its own, or none).
//
// Run-context names are skipped: runcontext owns them, and the concept guards
// (TestCLI_OneFlagNamePerRunContextConcept, TestNoFlag_CarriesAPartialRunContextChain)
// already hold every binding of one to the same chain.
func TestEnvVar_HasOneMeaningAcrossCommands(t *testing.T) {
	t.Parallel()

	owned := map[string]bool{}

	for _, v := range runcontext.All() {
		for _, key := range v.Keys() {
			owned[key] = true
		}
	}

	readers := map[string]map[string][]string{} // env key -> flag name -> sites
	types := map[string]map[string][]string{}   // env key -> flag type -> sites

	var walk func(path string, cmd *urfavecli.Command)

	walk = func(path string, cmd *urfavecli.Command) {
		for _, flag := range cmd.Flags {
			for _, key := range envKeysOf(t, flag) {
				if owned[key] {
					continue
				}

				if readers[key] == nil {
					readers[key] = map[string][]string{}
				}

				name := flagName(flag)
				readers[key][name] = append(readers[key][name], path+" --"+name)

				if types[key] == nil {
					types[key] = map[string][]string{}
				}

				kind := flagType(flag)
				types[key][kind] = append(types[key][kind], path+" --"+name)
			}
		}

		for _, sub := range cmd.Commands {
			walk(path+" "+sub.Name, sub)
		}
	}

	walk("forge-ci", cli.New(cli.BuildInfo{Version: "dev"}))

	if len(readers) == 0 {
		t.Fatal("no env-backed flags found; the walk, not the command tree, is what was measured")
	}

	if !slices.Contains(readers["ARTIFACT_NAME"]["artifact-name"], "forge-ci release resolve-metadata --artifact-name") {
		t.Fatal("the walk never reached release resolve-metadata --artifact-name; it is not auditing the tree")
	}

	for _, key := range slices.Sorted(maps.Keys(readers)) {
		if byName := readers[key]; len(byName) > 1 {
			t.Errorf("$%s is read under %d flag names:%s\n"+
				"    One environment name, one flag name. If these are the same setting, give every reader "+
				"the same flag name. If they are different settings, give the odd one out its own "+
				"environment name, or no env binding.", key, len(byName), listReaders("--", byName))
		}

		// The same flag name is not proof of the same meaning: BUILD_TYPES
		// was Android build types to one --build-types and library or
		// application to another. Meaning is not machine-readable; the type
		// is, and a value one reader parses as a number and another as text
		// is not one setting.
		if byType := types[key]; len(byType) > 1 {
			t.Errorf("$%s is read as %d flag types:%s\n"+
				"    One environment name, one type. Give every reader the same type, or give the odd one "+
				"out its own environment name.", key, len(byType), listReaders("", byType))
		}
	}
}

// flagType names the value type a flag parses, as the CLI reference shows it.
func flagType(flag urfavecli.Flag) string {
	if doc, ok := flag.(urfavecli.DocGenerationFlag); ok && doc.TypeName() != "" {
		return doc.TypeName()
	}

	return fmt.Sprintf("%T", flag)
}

func listReaders(prefix string, byName map[string][]string) string {
	var b strings.Builder

	for _, name := range slices.Sorted(maps.Keys(byName)) {
		b.WriteString("\n      " + prefix + name + ": " + strings.Join(byName[name], ", "))
	}

	return b.String()
}
