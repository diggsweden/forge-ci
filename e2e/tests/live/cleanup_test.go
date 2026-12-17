// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"os"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// TestCleanup sweeps any leftover fci-* scratch repositories and packages
// inside the forgeci account namespace.
func TestCleanup(t *testing.T) {
	if os.Getenv("FORGE_CI_E2E_RESET_NAMESPACE") != "1" {
		t.Skip("namespace reset requires just live-clean")
	}
	cfg, err := live.ConfigFromEnv()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	removed, err := labclient.ResetNamespace(workContext(t), labclient.SessionOptions{
		Account:      cfg.Account,
		ContractFile: cfg.ContractFile,
		Namespace:    cfg.Namespace,
		Endpoints:    cfg.Endpoints,
	})
	if err != nil {
		t.Fatalf("reset namespace %s: %v", cfg.Namespace, err)
	}

	t.Logf("swept %d leftover resource(s): %v", len(removed), removed)
}
