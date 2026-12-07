// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlanHostedMacOS_FixedCommandsAndBoundInputs(t *testing.T) {
	request := HostedMacOSRequest{Recipe: "go", Target: "darwin/arm64", SourceCommit: strings.Repeat("a", 40), BundleSHA256: strings.Repeat("b", 64),
		ToolchainVersion: "1.27.4", ToolchainLockSHA256: strings.Repeat("c", 64), XcodeBuild: "17B100", MacOSMinimum: "13.0", Binary: "example"}
	goPlan, err := PlanHostedMacOS(request)
	require.NoError(t, err)
	require.Equal(t, "macos-15", goPlan.Plan.Runner)
	require.Equal(t, []string{"go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly", "-o", ".forge-ci-build/example", "."}, goPlan.Plan.Command)
	require.Contains(t, goPlan.Plan.Environment, "GOTOOLCHAIN=local")
	require.Contains(t, goPlan.Plan.Environment, "CGO_ENABLED=0")

	again, err := PlanHostedMacOS(request)
	require.NoError(t, err)
	require.Equal(t, goPlan, again)

	for _, edit := range []func(*HostedMacOSRequest){
		func(r *HostedMacOSRequest) { r.ToolchainVersion = "1.27.5" },
		func(r *HostedMacOSRequest) { r.XcodeBuild = "17B101" },
		func(r *HostedMacOSRequest) { r.BundleSHA256 = strings.Repeat("d", 64) },
		func(r *HostedMacOSRequest) { r.ToolchainLockSHA256 = strings.Repeat("e", 64) },
		func(r *HostedMacOSRequest) { r.ExpectedSHA256 = strings.Repeat("f", 64) },
		func(r *HostedMacOSRequest) { r.CGO = true },
	} {
		changed := request
		edit(&changed)
		plan, err := PlanHostedMacOS(changed)
		require.NoError(t, err)
		require.NotEqual(t, goPlan.SHA256, plan.SHA256)
	}

	request.Recipe, request.Target, request.ToolchainVersion = "rust", "darwin/amd64", "1.91.1"
	rustPlan, err := PlanHostedMacOS(request)
	require.NoError(t, err)
	require.Equal(t, "macos-15-intel", rustPlan.Plan.Runner)
	require.Equal(t, []string{"cargo", "+1.91.1", "build", "--release", "--locked", "--target", "x86_64-apple-darwin", "--target-dir", ".forge-ci-build", "--bin", "example"}, rustPlan.Plan.Command)
	require.Equal(t, ".forge-ci-build/x86_64-apple-darwin/release/example", rustPlan.Plan.Output)
}

func TestPlanHostedMacOS_RefusesFloatingOrUnreviewableInputs(t *testing.T) {
	request := HostedMacOSRequest{Recipe: "go", Target: "darwin/amd64", SourceCommit: strings.Repeat("a", 40), BundleSHA256: strings.Repeat("b", 64),
		ToolchainVersion: "1.27.4", ToolchainLockSHA256: strings.Repeat("c", 64), XcodeBuild: "17B100", MacOSMinimum: "13.0", Binary: "example"}
	for _, edit := range []func(*HostedMacOSRequest){
		func(r *HostedMacOSRequest) { r.ToolchainVersion = "stable" },
		func(r *HostedMacOSRequest) { r.SourceCommit = "main" },
		func(r *HostedMacOSRequest) { r.BundleSHA256 = "" },
		func(r *HostedMacOSRequest) { r.ToolchainLockSHA256 = "unknown" },
		func(r *HostedMacOSRequest) { r.ExpectedSHA256 = "sha256:unknown" },
		func(r *HostedMacOSRequest) { r.XcodeBuild = "latest" },
		func(r *HostedMacOSRequest) { r.GoPackage = "./../outside" },
		func(r *HostedMacOSRequest) { r.GoPackage = "./cmd/..." },
		func(r *HostedMacOSRequest) { r.Binary = "--config" },
		func(r *HostedMacOSRequest) { r.Target = "macos-latest" },
		func(r *HostedMacOSRequest) { r.Recipe = "rust"; r.CGO = true },
	} {
		bad := request
		edit(&bad)
		_, err := PlanHostedMacOS(bad)
		require.Error(t, err)
	}
}
