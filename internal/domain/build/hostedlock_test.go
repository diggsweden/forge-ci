// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostedToolchain_RequiresExactLockAndObservedTools(t *testing.T) {
	for _, tc := range []struct{ recipe, target, version, compiler string }{
		{"go", "darwin/arm64", "1.27.4", "go version go1.27.4 darwin/arm64"},
		{"rust", "darwin/amd64", "1.91.1", "rustc 1.91.1\nhost: x86_64-apple-darwin\nrelease: 1.91.1"},
	} {
		t.Run(tc.recipe, func(t *testing.T) {
			lock := HostedToolchainLock{Schema: "forge-ci.hosted-toolchain.v1", Recipe: tc.recipe, Target: tc.target, Version: tc.version,
				XcodeBuild: "17B100", SDKVersion: "26.1", SDKBuild: "25B100", CompilerHash: strings.Repeat("a", 64)}
			body, err := json.Marshal(lock)
			require.NoError(t, err)

			plan := HostedMacOSPlan{Request: HostedMacOSRequest{Recipe: tc.recipe, Target: tc.target, ToolchainVersion: tc.version,
				XcodeBuild: lock.XcodeBuild, ToolchainLockSHA256: fmt.Sprintf("%x", sha256.Sum256(body))}}
			got, err := VerifyHostedToolchainLock(body, plan)
			require.NoError(t, err)
			require.Equal(t, lock, got)

			_, err = VerifyHostedToolchainLock(append(body, '\n'), plan)
			require.ErrorContains(t, err, "SHA-256 mismatch")

			changed := plan
			changed.Request.ToolchainVersion = "0.1.0"
			_, err = VerifyHostedToolchainLock(body, changed)
			require.ErrorContains(t, err, "does not describe")

			observed := HostedToolchainObservation{Platform: tc.target, Compiler: tc.compiler, CompilerHash: lock.CompilerHash,
				Xcode: "Xcode 26.1\nBuild version 17B100", SDKVersion: lock.SDKVersion, SDKBuild: lock.SDKBuild}
			require.NoError(t, CheckHostedToolchain(got, observed))

			for _, edit := range []func(*HostedToolchainObservation){
				func(o *HostedToolchainObservation) { o.Platform = "linux/amd64" },
				func(o *HostedToolchainObservation) { o.Compiler = strings.ReplaceAll(o.Compiler, tc.version, "0.1.0") },
				func(o *HostedToolchainObservation) { o.CompilerHash = strings.Repeat("b", 64) },
				func(o *HostedToolchainObservation) { o.Xcode = "Xcode 26.1\nBuild version 17B101" },
				func(o *HostedToolchainObservation) { o.SDKVersion = "26.2" },
				func(o *HostedToolchainObservation) { o.SDKBuild = "25B101" },
			} {
				drift := observed
				edit(&drift)
				require.Error(t, CheckHostedToolchain(got, drift))
			}
		})
	}
}
