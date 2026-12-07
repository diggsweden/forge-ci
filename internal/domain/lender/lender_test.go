// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package lender_test

import (
	"errors"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/lender"
)

func TestParsePlatform_AcceptsTheLendablePlatforms(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]lender.Platform{
		"linux/amd64":  lender.LinuxAMD64,
		"linux/arm64":  lender.LinuxARM64,
		"darwin/arm64": lender.DarwinARM64,
	} {
		got, err := lender.ParsePlatform(raw)
		if err != nil || got != want || got.String() != raw {
			t.Errorf("ParsePlatform(%q)=%v, %v; want %v", raw, got, err, want)
		}
	}
}

func TestParsePlatform_RefusesOtherPlatforms(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", "amd64", "darwin/amd64", "linux/riscv64", "windows/amd64", "linux/amd64/v2", "Linux/amd64"} {
		if _, err := lender.ParsePlatform(raw); !errors.Is(err, errs.ErrUsage) {
			t.Errorf("ParsePlatform(%q) err=%v, want ErrUsage", raw, err)
		}
	}
}

func TestParseLinuxArch_NamesTheLinuxPlatform(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]lender.Platform{"amd64": lender.LinuxAMD64, "arm64": lender.LinuxARM64} {
		got, err := lender.ParseLinuxArch(raw)
		if err != nil || got != want || !got.IsLinux() {
			t.Errorf("ParseLinuxArch(%q)=%v, %v; want %v", raw, got, err, want)
		}
	}

	for _, raw := range []string{"", "riscv64", "linux/amd64", "darwin/arm64"} {
		if _, err := lender.ParseLinuxArch(raw); !errors.Is(err, errs.ErrUsage) {
			t.Errorf("ParseLinuxArch(%q) err=%v, want ErrUsage", raw, err)
		}
	}

	if lender.DarwinARM64.IsLinux() {
		t.Error("darwin/arm64 is not Linux")
	}
}
