// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0

package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello from forge-ci-e2e" {
		t.Fatalf("unexpected greeting: %q", got)
	}
}
