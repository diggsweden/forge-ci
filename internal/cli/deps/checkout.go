// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package deps

import (
	"os"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// CheckoutProvider binds metadata discovery to the preflighted checkout
// destination, which is cmd's target (the global --server-url and
// --repository). The credential is checked against its ORIGINAL audience and
// the token it allows there replaces every token variable the adapter reads.
// Explicit file credentials override API auth too, including empty files. No
// process env is changed.
func CheckoutProvider(cmd *cli.Command, server string, credential runcontext.Credential, explicitToken bool) (provider.Provider, error) {
	forge := Forge(cmd)
	overlay := make(map[string]string)

	for _, key := range runcontext.Token().Keys() {
		overlay[key] = ""
	}

	overlay["GITLAB_TOKEN"], overlay["GH_TOKEN"] = "", ""
	token := credential.For(server)

	switch forge {
	case provider.ForgeGitHub:
		overlay["GITHUB_TOKEN"] = token
	case provider.ForgeGitLab:
		// A deliberately configured API PAT can discover metadata that a GitLab
		// job token cannot read. Explicit file input still overrides it, even empty.
		if apiToken := os.Getenv("GITLAB_TOKEN"); !explicitToken && apiToken != "" {
			overlay["GITLAB_TOKEN"] = apiToken
		} else if credential.GitUsername() == "gitlab-ci-token" {
			overlay["CI_JOB_TOKEN"] = token
		} else {
			overlay["GITLAB_TOKEN"] = token
		}
	case provider.ForgeForgejo:
		// The token is already checked for server: it goes under the name a
		// deliberate token uses, so the adapter does not bind it again.
		overlay[providerEnvKeysFor(forge).token.name] = token
	case provider.ForgeLocal:
		// Local metadata is empty and performs no API request.
	}

	to, err := targetOf(cmd)
	if err != nil {
		return nil, err
	}

	to.server = server

	return providerForWithEnv(forge, providerEnvironment(overlay), to)
}
