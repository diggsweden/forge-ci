// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package xcode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

const (
	buildAction = "build"
)

// HostedBuildInputs locates the verified source, plan and installed build tools.
type HostedBuildInputs struct {
	PlanSHA, LockPath, Workspace, Compiler, DeveloperDir, DependencyCache string
}

// BuildVerifiedHostedSource runs a canonical recipe after source intake and
// toolchain admission. It is for reviewed source on a disposable runner;
// Cargo build scripts and native tools are not sandboxed by this command.
func BuildVerifiedHostedSource(ctx context.Context, plan build.HostedMacOSPlan, inputs HostedBuildInputs) (HostedBinaryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return HostedBinaryReceipt{}, err
	}

	lockBytes, err := readHostedInput(inputs.LockPath, 1<<20)
	if err != nil {
		return HostedBinaryReceipt{}, fmt.Errorf("read toolchain lock: %w", err)
	}

	lock, err := build.VerifyHostedToolchainLock(lockBytes, plan)
	if err != nil {
		return HostedBinaryReceipt{}, err
	}

	workspace, err := filepath.Abs(inputs.Workspace)
	if err != nil {
		return HostedBinaryReceipt{}, err
	}

	source := filepath.Join(workspace, "source")
	home := filepath.Join(workspace, "home")

	tmp := filepath.Join(workspace, "tmp")
	for _, dir := range []string{home, tmp} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return HostedBinaryReceipt{}, fmt.Errorf("create private build directory: %w", err)
		}
	}

	cache := inputs.DependencyCache
	if info, err := os.Stat(cache); !filepath.IsAbs(cache) || err != nil || !info.IsDir() {
		return HostedBinaryReceipt{}, fmt.Errorf("provide an absolute path to the prepared dependency cache: %w", errs.ErrUsage)
	}

	tool, args, settings, err := hostedBuildInvocation(plan, lock, inputs.Compiler, cache, home)
	if err != nil {
		return HostedBinaryReceipt{}, err
	}

	cmd := safeexec.Command(ctx, tool, args...)
	cmd.Dir = source

	cmd.Env = append(append([]string{"PATH=/usr/bin:/bin", "LC_ALL=C", "TZ=UTC", "HOME=" + home,
		"TMPDIR=" + tmp, "DEVELOPER_DIR=" + inputs.DeveloperDir}, plan.Environment...), settings...)
	if err := cmd.Run(); err != nil {
		return HostedBinaryReceipt{}, safeexec.WrapError(err, tool, buildAction)
	}

	return verifyHostedBinaryAgainstPlan(ctx, plan, inputs.PlanSHA, filepath.Join(source, plan.Output))
}

func hostedBuildInvocation(plan build.HostedMacOSPlan, lock build.HostedToolchainLock, compiler, cache, home string) (string, []string, []string, error) {
	if lock.Recipe == "go" {
		if len(plan.Command) < 2 || !slices.Equal(plan.Command[:2], []string{"go", buildAction}) {
			return "", nil, nil, fmt.Errorf("unsupported Go recipe command: %w", errs.ErrValidation)
		}

		return compiler, plan.Command[1:], []string{"GOMODCACHE=" + cache, "GOCACHE=" + filepath.Join(home, "go-build"), "GOPROXY=off"}, nil
	}

	if lock.Recipe != "rust" || len(plan.Command) < 3 || !slices.Equal(plan.Command[:3], []string{"cargo", "+" + lock.Version, buildAction}) {
		return "", nil, nil, fmt.Errorf("unsupported Rust recipe command: %w", errs.ErrValidation)
	}

	for _, name := range []string{"config", "config.toml", "credentials", "credentials.toml"} {
		if _, err := os.Lstat(filepath.Join(cache, name)); !errors.Is(err, os.ErrNotExist) {
			return "", nil, nil, fmt.Errorf("prepared Cargo home must not contain configuration or credentials: %w", errs.ErrValidation)
		}
	}

	cargo := filepath.Join(filepath.Dir(compiler), "cargo")
	if err := verifyHostedCargo(cargo, lock.CargoHash); err != nil {
		return "", nil, nil, err
	}
	// This is the pinned real Cargo, not rustup's selector. Bind it to the
	// checked rustc and do not let Cargo fetch implicit toolchain dependencies.
	args := append([]string{buildAction, "--offline"}, plan.Command[3:]...)

	return cargo, args, []string{"RUSTC=" + compiler, "CARGO_HOME=" + cache}, nil
}

func verifyHostedCargo(path, expected string) error {
	if len(expected) != 64 || strings.ToLower(expected) != expected {
		return fmt.Errorf("the Rust build requires cargo_sha256 in the reviewed lock: %w", errs.ErrValidation)
	}

	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Size() <= 0 || info.Size() > 512<<20 {
		return fmt.Errorf("the Cargo binary must be a provisioned regular executable alongside rustc: %w", errs.ErrValidation)
	}

	file, err := cliio.OpenRegularNoFollow(path)
	if err != nil {
		return fmt.Errorf("open provisioned Cargo: %w", err)
	}

	defer func() { _ = file.Close() }()

	hash := sha256.New()

	n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
	if err != nil || n != info.Size() || hex.EncodeToString(hash.Sum(nil)) != expected {
		return fmt.Errorf("installed Cargo SHA-256 does not match the lock: %w", errs.ErrValidation)
	}

	return nil
}
