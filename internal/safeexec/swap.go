// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package safeexec

// SwapState is what the swap policy found when it did not refuse.
//
// The three states are not equivalent to an operator, so the gate reports
// which one applied instead of collapsing them into a bare nil. Rendering is the caller's job: safeexec stays free of output
// concerns, and the CLI layer already owns the annotations.
type SwapState int

const (
	// SwapAbsent means swap state was read and no swap area is active. The
	// policy held on its own terms; nothing to tell the operator.
	SwapAbsent SwapState = iota

	// SwapUndetermined means swap state could not be read at all — a
	// restricted container, a jail without /proc, a non-Linux runner. Swap
	// cannot be shown to be off, so the caller treats it as a finding of the
	// enforce-swap-protection setting: reported, it says so out loud;
	// enforced, it refuses.
	SwapUndetermined

	// SwapCgroupDisabled means the kernel has an active swap area, but the
	// cgroup v2 memory controller forbids this process to use it:
	// memory.swap.max is 0 for its cgroup or an ancestor. The kernel will not
	// swap the process's memory out, so the policy holds; the caller says
	// which cgroup was relied on, since the host itself still has swap.
	SwapCgroupDisabled
)

// String names the state for logs and test failures.
func (s SwapState) String() string {
	switch s {
	case SwapAbsent:
		return "absent"
	case SwapUndetermined:
		return "undetermined"
	case SwapCgroupDisabled:
		return "cgroup-disabled"
	}

	return "unknown"
}
