// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package safeexec_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

// writeProcSwaps creates a fake /proc/swaps body and points the kernel reader
// at it. The cgroup reader points at nothing, so the test host's own cgroup
// cannot pass a swap-enabled fixture.
func writeProcSwaps(t *testing.T, body string) {
	t.Helper()

	safeexec.UseProcSwapsFixture(t, writeSwapsFile(t, body))

	missing := filepath.Join(t.TempDir(), "missing")
	safeexec.UseCgroupFixture(t, missing, missing)
}

func writeSwapsFile(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "swaps")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestSwapEnabled_HeaderOnlyIsFalse(t *testing.T) {
	writeProcSwaps(t, "Filename\tType\tSize\tUsed\tPriority\n")

	on, err := safeexec.SwapEnabled()
	if err != nil {
		t.Fatal(err)
	}

	if on {
		t.Errorf("header-only /proc/swaps must report swap off")
	}
}

func TestSwapEnabled_ActiveSwapAreaIsTrue(t *testing.T) {
	writeProcSwaps(t, `Filename	Type	Size	Used	Priority
/dev/sda2	partition	2097148	0	-2
`)

	on, err := safeexec.SwapEnabled()
	if err != nil {
		t.Fatal(err)
	}

	if !on {
		t.Errorf("active swap area must report swap on")
	}
}

func TestSwapEnabled_ReadErrorIsIndeterminate(t *testing.T) {
	safeexec.UseProcSwapsFixture(t, filepath.Join(t.TempDir(), "does-not-exist"))

	on, err := safeexec.SwapEnabled()
	if err == nil {
		t.Fatal("expected non-nil error on missing /proc/swaps")
	}

	if on {
		t.Errorf("indeterminate state must NOT claim swap on")
	}
}

func TestRequireNoSwap_RefusesOnSwapOn(t *testing.T) {
	writeProcSwaps(t, `Filename	Type	Size	Used	Priority
/dev/sda2	partition	2097148	0	-2
`)

	state, _, err := safeexec.RequireNoSwap()
	if err == nil {
		t.Fatal("expected refusal on swap-enabled host")
	}

	if state != safeexec.SwapAbsent {
		t.Errorf("a refusal must not report a passing state; got %s", state)
	}

	if !errors.Is(err, errs.ErrInvalidConfig) {
		t.Errorf("expected ErrInvalidConfig (exit EX_CONFIG=78), got %v", err)
	}

	for _, want := range []string{"swapoff", "memory-swap equal to memory", "container.options", "memory_swap", "hosted runner", "--method=sigstore", "--method=kms", "ephemeral keys", "local key file is not remote KMS"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error message must mention %q for operator guidance; got:\n%s", want, err.Error())
		}
	}

	if strings.Contains(err.Error(), "does not yet provide") || strings.Contains(err.Error(), "outside forge-ci") || strings.Contains(err.Error(), "debug-allow-swap") {
		t.Fatalf("stale backend guidance: %v", err)
	}
}

func TestRequireNoSwap_PassesWhenSwapOff(t *testing.T) {
	writeProcSwaps(t, "Filename\tType\tSize\tUsed\tPriority\n")

	state, _, err := safeexec.RequireNoSwap()
	if err != nil {
		t.Errorf("expected nil on swap-off host, got %v", err)
	}

	// SwapAbsent, not SwapUndetermined: the file was read and reported no
	// swap area. The caller stays silent only for this state, so conflating
	// it with "we could not look" would put a notice on every clean run.
	if state != safeexec.SwapAbsent {
		t.Errorf("swap-off host reported %s, want absent", state)
	}
}

func TestRequireNoSwap_ReportsReadErrorAsUndetermined(t *testing.T) {
	safeexec.UseProcSwapsFixture(t, filepath.Join(t.TempDir(), "does-not-exist"))

	state, _, err := safeexec.RequireNoSwap()
	if err != nil {
		t.Errorf("unreadable swap state is the caller's to apply the setting to, got %v", err)
	}

	// Distinguishable from a clean run: the CLI applies the
	// enforce-swap-protection setting to this state, refusing when enforced.
	if state != safeexec.SwapUndetermined {
		t.Errorf("unreadable /proc/swaps reported %s, want undetermined — the skip would pass silently", state)
	}
}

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

// TestRequireNoSwap_CgroupSwapLimit: /proc/swaps is host-wide, so a job
// container sees the host's swap even when its cgroup forbids swap. Only
// memory.swap.max of exactly 0 on the process's cgroup or an ancestor passes;
// "max", a non-zero limit, missing files or cgroup v1 still refuse.
func TestRequireNoSwap_CgroupSwapLimit(t *testing.T) {
	const (
		header = "Filename\tType\tSize\tUsed\tPriority\n"
		active = header + "/dev/sda2\tpartition\t2097148\t0\t-2\n"
		job    = "0::/runner.slice/job.scope\n"
	)

	for _, tc := range []struct {
		name       string
		swaps      string
		selfCgroup string            // body of /proc/self/cgroup; "" leaves it missing
		limits     map[string]string // memory.swap.max per directory below the root
		wantState  safeexec.SwapState
		wantCgroup string
		wantErr    error
	}{
		{"no swap area", header, job, map[string]string{"runner.slice/job.scope": "max"}, safeexec.SwapAbsent, "", nil},
		{"own cgroup forbids swap", active, job, map[string]string{"runner.slice/job.scope": "0\n", "runner.slice": "max"}, safeexec.SwapCgroupDisabled, "runner.slice/job.scope", nil},
		{"ancestor forbids swap", active, job, map[string]string{"runner.slice/job.scope": "max", "runner.slice": "0\n"}, safeexec.SwapCgroupDisabled, "runner.slice", nil},
		{"ancestor above a missing file", active, job, map[string]string{"runner.slice": "0\n"}, safeexec.SwapCgroupDisabled, "runner.slice", nil},
		{"cgroup namespace root", active, "0::/\n", map[string]string{".": "0\n"}, safeexec.SwapCgroupDisabled, ".", nil},
		{"swap allowed everywhere", active, job, map[string]string{"runner.slice/job.scope": "max", "runner.slice": "max"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"non-zero limit", active, job, map[string]string{"runner.slice/job.scope": "4096\n"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"no memory.swap.max files", active, job, nil, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"no /proc/self/cgroup", active, "", map[string]string{".": "0\n"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"cgroup v1 only", active, "4:memory:/job\n", map[string]string{".": "0\n", "job": "0\n"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"path outside the cgroup namespace", active, "0::/../x\n", map[string]string{"../x": "0\n", "x": "0\n"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"hybrid v1 lines beside v2", active, "4:memory:/x\n1:name=systemd:/x\n0::/x\n", map[string]string{"x": "0\n"}, safeexec.SwapCgroupDisabled, "x", nil},
		{"zero only on a sibling", active, job, map[string]string{"runner.slice/job.scope": "max", "runner.slice/other.scope": "0\n", "runner.slice": "max"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
		{"empty v2 path", active, "0::\n", map[string]string{".": "0\n"}, safeexec.SwapAbsent, "", errs.ErrInvalidConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			safeexec.UseProcSwapsFixture(t, writeSwapsFile(t, tc.swaps))

			root := filepath.Join(t.TempDir(), "cgroup")
			for dir, limit := range tc.limits {
				writeFixtureFile(t, filepath.Join(root, dir, "memory.swap.max"), limit)
			}

			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}

			selfCgroup := filepath.Join(t.TempDir(), "cgroup")
			if tc.selfCgroup != "" {
				writeFixtureFile(t, selfCgroup, tc.selfCgroup)
			}

			safeexec.UseCgroupFixture(t, selfCgroup, root)

			wantCgroup := ""
			if tc.wantCgroup != "" {
				wantCgroup = filepath.Join(root, tc.wantCgroup)
			}

			state, cgroup, err := safeexec.RequireNoSwap()
			if state != tc.wantState || cgroup != wantCgroup || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("state = %s, cgroup = %q, err = %v; want %s, %q, %v", state, cgroup, err, tc.wantState, wantCgroup, tc.wantErr)
			}
		})
	}
}

func writeFixtureFile(t *testing.T, path, body string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
