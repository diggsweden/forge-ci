// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package hostedworkflow embeds the same fixed workflow that operators review.
package hostedworkflow

import _ "embed"

// File is the filename of the workflow installed in the lender repository.
const File = "forge-ci-hosted-smoke.yml"

//go:embed forge-ci-hosted-smoke.yml
var smoke string

// Smoke returns the reviewed smoke workflow bytes.
func Smoke() string { return smoke }
