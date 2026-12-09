// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build !noembeddocs

package docs

import "embed"

// Pages lists the embedded pages by command name, in the order
// `forge-ci docs` lists them: the first-steps pages first, then reference.
var Pages = []string{
	"README",
	"tutorial-first-pull-request",
	"github",
	"forgejo",
	"gitlab",
	"quickstart-setup-secrets",
	"setup-requirements",
	"artifacts-reference",
	"verification",
	"reference",
	"publishing",
	"ecosystems",
	"sbom",
	"runtime-images",
	"multiarch-images",
	"private-dependencies",
	"restricted-egress",
	"runners",
	"providers",
	"workflows",
	"components",
	"flows",
	"admin-policy",
	"reading-a-release-run",
	"failed-release-recovery",
	"threat-model",
	"github-release-images",
	"cli-reference",
}

//go:embed README.md tutorial-first-pull-request.md github.md forgejo.md gitlab.md
//go:embed quickstart-setup-secrets.md setup-requirements.md artifacts-reference.md
//go:embed verification.md reference.md publishing.md ecosystems.md
//go:embed sbom.md runtime-images.md multiarch-images.md private-dependencies.md runners.md
//go:embed providers.md workflows.md components.md flows.md admin-policy.md
//go:embed failed-release-recovery.md threat-model.md cli-reference.md
//go:embed github-release-images.md reading-a-release-run.md
//go:embed restricted-egress.md
var files embed.FS
