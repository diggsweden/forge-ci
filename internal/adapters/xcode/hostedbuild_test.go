// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package xcode

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/stretchr/testify/require"
)

func TestHostedBuildInvocationBindsProvisionedTools(t *testing.T) {
	cache, tools, home := t.TempDir(), t.TempDir(), t.TempDir()
	goPath := filepath.Join(tools, "go")
	tool, args, env, err := hostedBuildInvocation(build.HostedMacOSPlan{Command: []string{"go", "build", "-mod=readonly"}}, build.HostedToolchainLock{Recipe: "go"}, goPath, cache, home)
	require.NoError(t, err)
	require.Equal(t, goPath, tool)
	require.Equal(t, []string{"build", "-mod=readonly"}, args)
	require.Contains(t, env, "GOPROXY=off")

	compiler := filepath.Join(tools, "rustc")
	cargo := filepath.Join(tools, "cargo")
	body := []byte("pinned Cargo fixture bytes")
	require.NoError(t, os.WriteFile(cargo, body, 0o700))
	lock := build.HostedToolchainLock{Recipe: "rust", Version: "1.91.1", CargoHash: fmt.Sprintf("%x", sha256.Sum256(body))}
	plan := build.HostedMacOSPlan{Command: []string{"cargo", "+1.91.1", "build", "--release", "--locked", "--target", "aarch64-apple-darwin"}}
	tool, args, env, err = hostedBuildInvocation(plan, lock, compiler, cache, home)
	require.NoError(t, err)
	require.Equal(t, cargo, tool)
	require.Equal(t, []string{"build", "--offline", "--release", "--locked", "--target", "aarch64-apple-darwin"}, args)
	require.Contains(t, env, "RUSTC="+compiler)
	require.NoError(t, os.WriteFile(cargo, []byte("replaced"), 0o700))

	tool, args, env, err = hostedBuildInvocation(plan, lock, compiler, cache, home)
	require.Empty(t, tool)
	require.Empty(t, args)
	require.Empty(t, env)
	require.ErrorContains(t, err, "Cargo SHA-256 does not match")
	require.NoError(t, os.WriteFile(filepath.Join(cache, "config.toml"), []byte("unreviewed settings"), 0o600))
	tool, args, env, err = hostedBuildInvocation(plan, lock, compiler, cache, home)
	require.Empty(t, tool)
	require.Empty(t, args)
	require.Empty(t, env)
	require.ErrorContains(t, err, "must not contain configuration or credentials")
}
