// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// The swapfixture build reads FORGE_CI_PROC_SWAPS by design; this test holds
// the release build to ignoring it.

//go:build linux && !swapfixture

package safeexec_test

import (
	"errors"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

// TestRequireNoSwap_IgnoresTheEnvironment: the job's environment cannot
// replace the kernel's answer. FORGE_CI_PROC_SWAPS, the old test hook, names
// a swap-free file while the kernel reports swap; the policy still refuses.
func TestRequireNoSwap_IgnoresTheEnvironment(t *testing.T) {
	writeProcSwaps(t, "Filename\tType\tSize\tUsed\tPriority\n/dev/sda2\tpartition\t2097148\t0\t-2\n")
	t.Setenv("FORGE_CI_PROC_SWAPS", writeSwapsFile(t, "Filename\tType\tSize\tUsed\tPriority\n"))

	if state, _, err := safeexec.RequireNoSwap(); !errors.Is(err, errs.ErrInvalidConfig) {
		t.Fatalf("an environment-named swaps file passed as %s, %v; want the refusal", state, err)
	}
}
