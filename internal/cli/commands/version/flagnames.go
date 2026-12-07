// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package version

// Shared flag names and defaults for the version package. Each name that
// repeats across command definitions is declared once here, so spellings
// cannot drift between verbs and the package stays under goconst's literal
// budget. Values are part of the CLI contract — docs/cli-reference.md is
// generated from them and a sync test gates any change.
const (
	flagTag           = "tag"
	flagBranch        = "branch"
	flagRepositoryURL = "repository-url"
	flagProjectType   = "project-type"
	flagChangelogFile = "changelog-file"
	// defaultCommitMessageFile is the commit message render-changelog writes
	// and commit-changelog-release commits with.
	defaultCommitMessageFile = "commit-msg.txt"
	// defaultCommitBodyFile is the commit body render-changelog writes and
	// commit-changelog-release removes after the release commit.
	defaultCommitBodyFile = "commit-body.txt"
)
