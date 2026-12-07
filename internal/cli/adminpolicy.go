// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cli

import (
	"context"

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
	return []cli.Flag{&cli.StringSliceFlag{
		Name:     flagEnforce,
		Category: "Administrator policy",
		Usage: "enforcement setting as NAME=true|false, NAME one of " + enforcement.CheckNames() +
			" (default: the engine's embedded policy); false reports that check's findings without blocking. Repeatable, each NAME once. " +
			"Read only from the command line, never from the environment; the receipt names its source as flag",
		Validator: func(values []string) error {
			_, err := enforcement.ParseAdminFlags(values)

			return err
		},
	}}
}

// withAdminPolicy hands the administrator settings given on this command
// line to the gates. Values were admitted by the flag's validator.
func withAdminPolicy(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	admin, err := enforcement.ParseAdminFlags(cmd.StringSlice(flagEnforce))
	if err != nil {
		return ctx, err
	}

	return appenforcement.WithAdmin(ctx, admin), nil
}
