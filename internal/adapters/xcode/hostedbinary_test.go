// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package xcode

import (
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/build"
)

func TestVerifyHostedBinary_PlanAndNativeMachO(t *testing.T) {
	const (
		arm   = "darwin/arm64"
		intel = "darwin/amd64"
	)

	modern := []uint32{0x32, 24, 1, 13 << 16, 15 << 16, 0}
	legacy := []uint32{0x24, 16, 12 << 16, 15 << 16}
	fixture := func(cpu macho.Cpu, commands []uint32, count uint32) []byte {
		var body []byte
		for _, word := range append([]uint32{
			macho.Magic64, uint32(cpu), 0, uint32(macho.TypeExec), count, uint32(len(commands) * 4), 0, 0,
		}, commands...) {
			body = binary.LittleEndian.AppendUint32(body, word)
		}

		return body
	}
	validArm := fixture(macho.CpuArm64, modern, 1)

	validIntel := fixture(macho.CpuAmd64, legacy, 1)
	for _, tc := range []struct {
		name, target, floor, failure string
		body                         []byte
		wrongSHA                     bool
	}{
		{"modern arm64", arm, "13.0", "", validArm, false},
		{"legacy intel", intel, "13.0", "", validIntel, false},
		{"wrong cpu", intel, "13.0", "expected a thin", validArm, false},
		{"wrong minimum", arm, "12.0", "requires a newer macOS", validArm, false},
		{"changed binary", arm, "13.0", "SHA-256 does not match", validArm, true},
		{"truncated", arm, "13.0", "expected a thin", validArm[:len(validArm)-1], false},
		{"iOS", arm, "13.0", "expected a thin", fixture(macho.CpuArm64, []uint32{0x32, 24, 2, 13 << 16, 15 << 16, 0}, 1), false},
		{"ambiguous target", arm, "13.0", "expected a thin", fixture(macho.CpuArm64, append(append([]uint32(nil), modern...), legacy...), 2), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			digest := fmt.Sprintf("%x", sha256.Sum256(tc.body))

			expected := digest
			if tc.wrongSHA {
				expected = strings.Repeat("d", 64)
			}

			plan, err := build.PlanHostedMacOS(build.HostedMacOSRequest{Recipe: "rust", Target: tc.target, SourceCommit: strings.Repeat("a", 40),
				BundleSHA256: strings.Repeat("b", 64), ToolchainVersion: "1.91.1", ToolchainLockSHA256: strings.Repeat("c", 64),
				XcodeBuild: "16F6", MacOSMinimum: tc.floor, Binary: "fixture", ExpectedSHA256: expected})
			require.NoError(t, err)
			data, err := json.Marshal(plan)
			require.NoError(t, err)

			planPath, bin := filepath.Join(dir, "plan.json"), filepath.Join(dir, "fixture")
			require.NoError(t, os.WriteFile(planPath, data, 0o600))
			require.NoError(t, os.WriteFile(bin, tc.body, 0o600))

			receipt, err := VerifyHostedBinary(t.Context(), planPath, plan.SHA256, bin)
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)

				return
			}

			require.NoError(t, err)
			require.Equal(t, digest, receipt.SHA256)
			require.Equal(t, tc.target, receipt.Target)
			require.Equal(t, plan.SHA256, receipt.PlanSHA256)
		})
	}
}
