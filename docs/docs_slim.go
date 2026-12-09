// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build noembeddocs

package docs

import "embed"

// Pages is empty when built with -tags noembeddocs (CI engine layer builds),
// decoupling Markdown documentation edits from the reproducible engine binary hash.
var Pages []string

var files embed.FS
