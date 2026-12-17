// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import "github.com/urfave/cli/v3"

// NewHosted returns the top-level `hosted` subgroup containing the hosted
// lending/macOS build workflow commands under concise ADR-0003 verb names.
func NewHosted() *cli.Command {
	return &cli.Command{
		Name:  "hosted",
		Usage: "hosted build lending and transfer operations (init, plan, pack, dispatch, fetch, build)",
		Commands: []*cli.Command{
			hostedInitCmd(),
			hostedDispatchCmd(),
			hostedFetchCmd(),
			hostedPackCmd(),
			hostedPlanCmd(),
			hostedUnpackCmd(),
			hostedTransferCmd(),
			hostedValidateGroup(),
			hostedBuildCmd(),
		},
	}
}

func hostedValidateGroup() *cli.Command {
	return &cli.Command{
		Name:  "validate",
		Usage: "validate hosted runner binaries and toolchain prerequisites",
		Commands: []*cli.Command{
			hostedVerifyBinaryCmd(),
			hostedCheckToolchainCmd(),
		},
	}
}
