// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli

import (
	"context"
	"strings"

	"github.com/urfave/cli/v3"

	appenforcement "github.com/diggsweden/forge-ci/internal/app/enforcement"
	"github.com/diggsweden/forge-ci/internal/domain/enforcement"
)

// flagEnforce carries the enforcement settings, one NAME=true|false a value.
const flagEnforce = "enforce"

// adminPolicyFlags are the enforcement settings. Their only source is the
// command line that runs the engine: the flag deliberately has no Sources,
// so no environment variable, plan file or project setting can supply one,
// and each setting may be given once. They are administrator policy only
// where the administrator writes that command line; the receipt therefore
// names the mechanism, flag, not an owner. Unset, a setting keeps the
// default embedded in this engine.
func adminPolicyFlags() []cli.Flag {
	return []cli.Flag{&settingsFlag{
		Name:     flagEnforce,
		Category: "Administrator policy",
		Usage: "enforcement setting as NAME=true|false, NAME one of " + enforcement.CheckNames() +
			" (default: the engine's embedded policy); false reports that check's findings without blocking. One setting per --enforce; a comma never separates two. Repeatable, each NAME once. " +
			"Read only from the command line, never from the environment; the receipt names its source as flag",
		Validator: func(values []string) error {
			_, err := enforcement.ParseAdminFlags(values)

			return err
		},
	}}
}

// settingsFlag takes each --enforce value whole. A string slice flag splits
// a value at commas on most commands but not on those that disable it, so
// one argument would mean two settings or one malformed one depending on
// where it is given; here "a=true,b=false" is always one malformed setting.
type settingsFlag = cli.FlagBase[[]string, cli.StringConfig, *settingValues]

// settingValues appends each value as given, never split.
type settingValues struct{ values *[]string }

func (*settingValues) Create(defaults []string, dest *[]string, _ cli.StringConfig) cli.Value {
	*dest = append([]string{}, defaults...)

	return &settingValues{values: dest}
}

func (*settingValues) ToString(values []string) string { return strings.Join(values, ", ") }

func (v *settingValues) Set(value string) error {
	*v.values = append(*v.values, value)

	return nil
}

func (v *settingValues) String() string {
	if v.values == nil {
		return ""
	}

	return strings.Join(*v.values, ", ")
}

func (v *settingValues) Get() any { return *v.values }

// withAdminPolicy hands the administrator settings given on this command
// line to the gates. Values were admitted by the flag's validator.
func withAdminPolicy(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	admin, err := enforcement.ParseAdminFlags(cmd.StringSlice(flagEnforce))
	if err != nil {
		return ctx, err
	}

	return appenforcement.WithAdmin(ctx, admin), nil
}
