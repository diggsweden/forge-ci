// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// TestPreflight validates the forge-lab contract and verifies read-only API
// access to every configured endpoint without writing anything to the lab.
func TestPreflight(t *testing.T) {
	cfg, err := live.ConfigFromEnv()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	explained, path, err := live.ExplainContract(cfg)
	if err != nil {
		t.Fatalf("load forge-lab contract: %v", err)
	}

	t.Logf("contract: %s\n%s", path, explained)

	openLabDrivers(t)
}
