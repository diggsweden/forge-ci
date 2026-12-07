// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli_test

import (
	"context"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	internalcli "github.com/diggsweden/forge-ci/internal/cli"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
)

// urfave/cli takes the first backticked word of a flag's Usage as the value
// placeholder in --help, so `--plan config parse-artifacts` would replace
// "string". Flag usages quote with double quotes instead.
func TestFlagUsage_HasNoBacktick(t *testing.T) {
	t.Parallel()

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		for _, flag := range cmd.Flags {
			usage, ok := flag.(interface{ GetUsage() string })
			if ok && strings.Contains(usage.GetUsage(), "`") {
				t.Errorf("%s --%s: usage has a backtick, which --help turns into the value placeholder: %s",
					path, flag.Names()[0], usage.GetUsage())
			}
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+" "+sub.Name)
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}

// Every visible command and flag carries its own description: an empty one
// leaves --help bare and makes the reference fall back to a placeholder that
// says nothing ("Sets plan.").
func TestCommandAndFlagUsage_IsNotEmpty(t *testing.T) {
	t.Parallel()

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		if strings.TrimSpace(cmd.Usage) == "" {
			t.Errorf("%s: command has no Usage", path)
		}

		for _, flag := range cmd.Flags {
			if visible, ok := flag.(cli.VisibleFlag); ok && !visible.IsVisible() {
				continue
			}

			usage, ok := flag.(interface{ GetUsage() string })
			if ok && strings.TrimSpace(usage.GetUsage()) == "" {
				t.Errorf("%s --%s: flag has no Usage", path, flag.Names()[0])
			}
		}

		for _, sub := range cmd.Commands {
			if !sub.Hidden {
				walk(sub, path+" "+sub.Name)
			}
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}

// Secrets never reach argv (internal/cli/secret): a flag that carries
// signing material or a credential takes a file ("-" for stdin) and falls
// back to an environment variable through secret.Resolve. A plain string flag
// whose name says it holds encoded or secret content would put the secret in
// the process listing. Non-secret encoded bodies (xcconfig, export options)
// stay allowed: their usage names no credential.
func TestSecretFlags_TakeAFileNotAValue(t *testing.T) {
	t.Parallel()

	credential := regexp.MustCompile(`(?i)\b(certificate|private key|provisioning profile|password|passphrase|token|keystore)\b`)
	secretName := regexp.MustCompile(`(^|-)(password|passphrase|token|secret|private-key)$`)

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		for _, flag := range cmd.Flags {
			if _, ok := flag.(*cli.StringFlag); !ok {
				continue
			}

			name := flag.Names()[0]
			usage := ""

			if u, ok := flag.(interface{ GetUsage() string }); ok {
				usage = u.GetUsage()
			}

			if secretName.MatchString(name) || (strings.HasSuffix(name, "-base64") && credential.MatchString(usage)) {
				t.Errorf("%s --%s: carries a secret as an argv value; take --%s-file and resolve it through the secret package",
					path, name, strings.TrimSuffix(name, "-base64"))
			}
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+" "+sub.Name)
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}

// A key=value is one value even when its data contains commas. Exercise each
// declared pair flag through the real parser while replacing only the action:
// no registry, build tool or provider is involved in this contract.
func TestKeyValueSliceFlags_PreserveCommas(t *testing.T) {
	t.Parallel()

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		for _, flag := range cmd.Flags {
			slice, ok := flag.(*cli.StringSliceFlag)
			// A validated pair flag, such as --enforce NAME=true|false, admits
			// only closed values, none of which holds a comma.
			if !ok || !strings.Contains(slice.Usage, "=") || slice.Validator != nil {
				continue
			}

			t.Run(path+"/"+slice.Name, func(t *testing.T) {
				var values []string

				probe := &cli.Command{
					Name: "pair", Flags: []cli.Flag{slice},
					DisableSliceFlagSeparator: cmd.DisableSliceFlagSeparator,
					Action: func(_ context.Context, parsed *cli.Command) error {
						values = parsed.StringSlice(slice.Name)

						return nil
					},
				}
				want := []string{"key=one,two", "other=three,four"}

				if err := probe.Run(t.Context(), []string{"pair", "--" + slice.Name, want[0], "--" + slice.Name, want[1]}); err != nil {
					t.Fatal(err)
				}

				if !reflect.DeepEqual(values, want) {
					t.Errorf("pair data split on commas: got %q, want %q; disable the command's slice separator", values, want)
				}
			})
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+"/"+sub.Name)
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}

// "plan" alone names no document: forge-ci reads a config plan, image plans,
// a prepare plan and the $FORGE_CI_PLAN flag plan. A flag says which one
// (--image-plan, --config-plan-json, --plan-file, ...).
func TestFlagNames_NoBarePlan(t *testing.T) {
	t.Parallel()

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		for _, flag := range cmd.Flags {
			for _, name := range flag.Names() {
				if name == "plan" {
					t.Errorf("%s --plan: name the plan the flag reads (e.g. --image-plan)", path)
				}
			}
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+" "+sub.Name)
		}
	}

	walk(internalcli.New(internalcli.BuildInfo{}), "forge-ci")
}

// A root flag reaches every command, and urfave/cli lets a command's own flag
// of the same name take its place without a word. A command flag named like a
// run fact the root reads from the forge (--repository, --server-url) would
// read another value than the one the global's help and sources promise, so
// none may.
func TestCommandFlags_ShadowNoRunFact(t *testing.T) {
	t.Parallel()

	root := internalcli.New(internalcli.BuildInfo{})

	globals := map[string]bool{}
	for _, flag := range cienv.GlobalFlags() {
		for _, name := range flag.Names() {
			globals[name] = true
		}
	}

	var walk func(cmd *cli.Command, path string)

	walk = func(cmd *cli.Command, path string) {
		for _, flag := range cmd.Flags {
			for _, name := range flag.Names() {
				if globals[name] {
					t.Errorf("%s --%s: shadows the global --%s; read the global instead", path, name, name)
				}
			}
		}

		for _, sub := range cmd.Commands {
			walk(sub, path+" "+sub.Name)
		}
	}

	for _, sub := range root.Commands {
		walk(sub, "forge-ci "+sub.Name)
	}
}
