// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// demoConsumers is where the built-in demos live in the repository: each
// demo's consumer is demoConsumers/<name>/consumer.
const demoConsumers = "test/live/fixtures/consumers"

// DemoCheckout makes the built-in demo name of repo, its
// test/live/fixtures/consumers/<name>/consumer, a repository of one commit
// at destination, which a consumer trial reads like any clean consumer
// checkout. destination must be an empty directory or not exist yet. env is
// git's environment; stderr takes git's diagnostics.
func DemoCheckout(ctx context.Context, env []string, stderr io.Writer, repo, name, destination string) error {
	if !demoName.MatchString(name) {
		return fmt.Errorf("demo name must be lowercase letters, digits and hyphens, got %q: %w", name, errs.ErrValidation)
	}

	if destination == "" {
		return fmt.Errorf("the demo checkout needs a destination: %w", errs.ErrValidation)
	}

	source := filepath.Join(repo, demoConsumers, name, "consumer")
	if !isDir(source) {
		return fmt.Errorf("no demo %q in %s: %w", name, demoConsumers, errs.ErrValidation)
	}

	entries, err := os.ReadDir(destination)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if len(entries) > 0 {
		return fmt.Errorf("the demo checkout %q exists and is not empty: %w", destination, errs.ErrValidation)
	}

	if err := os.MkdirAll(destination, 0o700); err != nil {
		return err
	}

	if err := os.CopyFS(destination, os.DirFS(source)); err != nil {
		return fmt.Errorf("copy the %s demo: %w", name, err)
	}

	git := func(args ...string) error {
		return runTool(ctx, env, nil, stderr, stderr, "git", append([]string{"-C", destination}, args...)...)
	}

	if err := git("init", "--quiet", "--object-format=sha1", "--initial-branch=main"); err != nil {
		return err
	}

	if err := git("add", "--all"); err != nil {
		return err
	}

	return git("-c", "user.name=Forge CI demo", "-c", "user.email=demo@forge-ci.invalid",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "--quiet", "-m", "feat: add the "+name+" demo")
}
