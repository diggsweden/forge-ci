// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package trivy wraps the system `trivy` binary. The runtime image
// bakes trivy in; local runs need it on PATH.
package trivy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/security"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

// Adapter wraps the trivy binary. Bin is overridable for tests.
type Adapter struct {
	Bin     string // empty → "trivy"
	sources security.TrivyDBSources
}

// New configures the system Trivy. Mirrors replace, rather than extend,
// the default repositories. Only the trusted command wires these values.
func New(sources security.TrivyDBSources) *Adapter { return &Adapter{sources: sources} }

// RunInherit invokes `trivy` with args, streaming stdout/stderr, and returns
// the process exit code and any error from starting or waiting.
//
// Trivy runs with only safeexec.GateToolEnv from the environment, since
// TRIVY_* variables would override the engine's flags, with configuration
// file loading disabled, in a private empty working directory, so nothing in
// the caller's directory is discovered. Path arguments must therefore be
// absolute.
func (a *Adapter) RunInherit(ctx context.Context, stdout, stderr io.Writer, args ...string) (int, error) {
	cache, maxAge := a.sources.LocalCache()
	if cache != "" && len(args) > 0 && args[0] == imageCommand {
		if err := a.checkCachedImage(ctx, stderr, args, cache, maxAge); err != nil {
			return -1, err
		}
	}

	return a.run(ctx, stdout, stderr, args...)
}

func (a *Adapter) checkCachedImage(ctx context.Context, stderr io.Writer, args []string, cache string, maxAge time.Duration) error {
	if !slices.Contains(args, "--input") {
		return fmt.Errorf("cache-only Trivy requires a local OCI layout: %w", errs.ErrUsage)
	}

	for _, file := range []string{"db/trivy.db", "java-db/trivy-java.db"} {
		info, err := os.Stat(filepath.Join(cache, file))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("cache-only Trivy requires a staged %s: %w", file, errs.ErrPrerequisite)
		}
	}

	var metadata bytes.Buffer

	code, err := a.run(ctx, &metadata, stderr, "version", "--format", "json")
	if err != nil {
		return err
	}

	if code != 0 {
		return fmt.Errorf("read cached Trivy database metadata (exit %d): %w", code, errs.ErrPrerequisite)
	}

	dbs, err := security.ParseTrivyDatabases(metadata.Bytes())
	if err != nil {
		return fmt.Errorf("cache-only Trivy cannot read staged database metadata: %w: %w", err, errs.ErrPrerequisite)
	}

	return dbs.CheckFresh(time.Now(), maxAge)
}

func (a *Adapter) run(ctx context.Context, stdout, stderr io.Writer, args ...string) (int, error) {
	dir, err := os.MkdirTemp("", "forge-ci-trivy-*")
	if err != nil {
		return -1, fmt.Errorf("create trivy working directory: %w", err)
	}

	defer func() { _ = os.RemoveAll(dir) }()

	var sources []string
	if len(args) > 0 && args[0] == imageCommand {
		sources = a.sources.ImageArgs()
	}

	cache, err := a.cacheDir()
	if err != nil {
		return -1, err
	}

	if cache != "" {
		sources = append(sources, "--cache-dir", cache)
	}

	cmd := safeexec.Command(ctx, a.bin(), slices.Concat(args, sources, []string{"--config="})...)
	cmd.Env = safeexec.GateToolEnv(os.Environ())
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err = cmd.Run()
	if err == nil {
		return 0, nil
	}

	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), nil
	}

	// A non-exit failure (most commonly trivy missing from PATH) is a
	// missing prerequisite, not an internal bug: EX_CONFIG (78), not the
	// unclassified EX_SOFTWARE (70).
	return -1, safeexec.WrapError(err, a.bin(), safeexec.FirstArg(args))
}

func (a *Adapter) cacheDir() (string, error) {
	if staged, _ := a.sources.LocalCache(); staged != "" {
		return staged, nil
	}

	vulnerability, java := a.sources.Mirrors()
	if vulnerability == "" {
		return "", nil // Leave Trivy's connected default untouched.
	}

	root := os.Getenv("XDG_CACHE_HOME")
	if root == "" {
		var err error

		root, err = os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("locate Trivy mirror cache (set an absolute XDG_CACHE_HOME): %w: %w", err, errs.ErrPrerequisite)
		}
	}

	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("the Trivy mirror cache root must be absolute: %w", errs.ErrPrerequisite)
	}
	// Trivy can reuse warm metadata before consulting its repository flags.
	// Do not inherit the public cache or another mirror pair's databases.
	key := sha256.Sum256([]byte(vulnerability + "\x00" + java))

	return filepath.Join(root, "forge-ci", "trivy-mirrors", hex.EncodeToString(key[:])), nil
}

func (a *Adapter) bin() string {
	if a.Bin != "" {
		return a.Bin
	}

	return "trivy"
}
