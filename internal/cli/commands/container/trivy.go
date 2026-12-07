// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
)

func imageScanner(cmd *cli.Command) (*trivy.Adapter, error) {
	sources, err := commonflags.TrivyDBSources(cmd)
	if err != nil {
		return nil, err
	}

	return trivy.New(sources), nil
}
