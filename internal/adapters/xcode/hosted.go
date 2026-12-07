// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package xcode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

// CheckHostedMacOS observes a toolchain already provisioned by the runner.
// It verifies the named compiler before executing it and never runs project code.
func CheckHostedMacOS(ctx context.Context, planPath, expectedSHA, lockPath, compiler, developerDir string) (build.HostedToolchainObservation, error) {
	if runtime.GOOS != "darwin" {
		return build.HostedToolchainObservation{}, fmt.Errorf("hosted toolchain preflight requires native macOS: %w", errs.ErrValidation)
	}

	lock, err := loadHostedToolchain(planPath, expectedSHA, lockPath)
	if err != nil {
		return build.HostedToolchainObservation{}, err
	}

	if !filepath.IsAbs(compiler) || !filepath.IsAbs(developerDir) || filepath.Base(developerDir) != "Developer" {
		return build.HostedToolchainObservation{}, fmt.Errorf("provide absolute trusted compiler and Xcode Contents/Developer paths: %w", errs.ErrUsage)
	}

	if runtime.GOOS+"/"+runtime.GOARCH != lock.Target {
		return build.HostedToolchainObservation{}, fmt.Errorf("runner architecture differs from the lock: %w", errs.ErrValidation)
	}

	name, versionArg := "go", "version"
	if lock.Recipe == "rust" {
		name, versionArg = "rustc", "-vV"
	}

	digest, err := checkCompiler(compiler, name, lock.CompilerHash)
	if err != nil {
		return build.HostedToolchainObservation{}, err
	}

	env := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "DEVELOPER_DIR=" + developerDir, "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off"}
	translation := safeexec.Command(ctx, "/usr/sbin/sysctl", "-i", "-n", "sysctl.proc_translated")
	translation.Dir, translation.Env = "/", env

	var mode hostedProbeOutput

	translation.Stdout = &mode
	if err := translation.Run(); err != nil {
		return build.HostedToolchainObservation{}, safeexec.WrapError(err, "/usr/sbin/sysctl", "probe translation status")
	}

	if result := strings.TrimSpace(mode.String()); result != "" && result != "0" {
		return build.HostedToolchainObservation{}, fmt.Errorf("runner is using CPU translation or its native status is unknown: %w", errs.ErrValidation)
	}

	observation := build.HostedToolchainObservation{Platform: runtime.GOOS + "/" + runtime.GOARCH, CompilerHash: digest}
	for _, probe := range []struct {
		name string
		args []string
		out  *string
	}{
		{compiler, []string{versionArg}, &observation.Compiler},
		{"/usr/bin/xcodebuild", []string{"-version"}, &observation.Xcode},
		{"/usr/bin/xcrun", []string{"--sdk", "macosx", "--show-sdk-version"}, &observation.SDKVersion},
		{"/usr/bin/xcrun", []string{"--sdk", "macosx", "--show-sdk-build-version"}, &observation.SDKBuild},
	} {
		value, err := probeToolchain(ctx, env, probe.name, probe.args)
		if err != nil {
			return build.HostedToolchainObservation{}, err
		}

		*probe.out = value
	}

	if err := build.CheckHostedToolchain(lock, observation); err != nil {
		return build.HostedToolchainObservation{}, err
	}

	return observation, nil
}

func readHostedInput(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, fmt.Errorf("expected a bounded regular file: %w", errs.ErrValidation)
	}

	file, err := cliio.OpenRegularNoFollow(path)
	if err != nil {
		return nil, err
	}

	defer func() { _ = file.Close() }()

	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("input exceeds limit: %w", errs.ErrValidation)
	}

	return body, err
}

type hostedProbeOutput struct{ bytes.Buffer }

func (output *hostedProbeOutput) Write(p []byte) (int, error) {
	if len(p) > 16<<10-output.Len() {
		return 0, fmt.Errorf("unexpectedly large toolchain probe output: %w", errs.ErrValidation)
	}

	return output.Buffer.Write(p)
}

func probeToolchain(ctx context.Context, env []string, name string, args []string) (string, error) {
	cmd := safeexec.Command(ctx, name, args...)
	cmd.Dir, cmd.Env = "/", env

	var stdout hostedProbeOutput

	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", safeexec.WrapError(err, name, "probe toolchain")
	}

	return strings.TrimSpace(stdout.String()), nil
}

func checkCompiler(compiler, name, expected string) (string, error) {
	if filepath.Base(compiler) != name {
		return "", fmt.Errorf("expected an explicit %s executable, not a toolchain selector: %w", name, errs.ErrUsage)
	}

	if info, err := os.Stat(compiler); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("compiler path does not name a regular executable: %w", errs.ErrValidation)
	}

	file, err := cliio.OpenRegularNoFollow(compiler)
	if err != nil {
		return "", fmt.Errorf("open installed compiler: %w", err)
	}

	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 512<<20 {
		return "", fmt.Errorf("compiler is not a bounded regular executable: %w", errs.ErrValidation)
	}

	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))

	digest := hex.EncodeToString(hash.Sum(nil))
	if err != nil || n != info.Size() || digest != expected {
		return "", fmt.Errorf("installed compiler SHA-256 does not match the lock: %w", errs.ErrValidation)
	}

	return digest, nil
}

func loadHostedToolchain(planPath, expectedSHA, lockPath string) (build.HostedToolchainLock, error) {
	planBytes, err := readHostedInput(planPath, 16<<10)
	if err != nil {
		return build.HostedToolchainLock{}, fmt.Errorf("read build plan: %w", err)
	}

	plan, err := build.VerifyHostedMacOSPlan(planBytes, expectedSHA)
	if err != nil {
		return build.HostedToolchainLock{}, err
	}

	lockBytes, err := readHostedInput(lockPath, 1<<20)
	if err != nil {
		return build.HostedToolchainLock{}, fmt.Errorf("read toolchain lock: %w", err)
	}

	lock, err := build.VerifyHostedToolchainLock(lockBytes, plan)
	if err != nil {
		return build.HostedToolchainLock{}, err
	}

	return lock, nil
}
