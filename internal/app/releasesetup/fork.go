// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package releasesetup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	domain "github.com/diggsweden/forge-ci/internal/domain/consumer"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// ForkSetupInput drives SetupFork.
type ForkSetupInput struct {
	Root   string
	Fork   domain.ForkInput
	DryRun bool
	Force  bool
}

// ForkSetupResult summarizes the files written (or proposed under DryRun) and
// the ordered bootstrap checklist for the fork operator.
type ForkSetupResult struct {
	Written      []string
	Conflicts    []string
	Placeholders []string
	Steps        []string
	DryRun       bool
}

// SetupFork renders and installs a Forgejo or GitLab softfork overlay inside
// a local forge-ci checkout without touching upstream Go source files.
func SetupFork(in ForkSetupInput) (ForkSetupResult, error) {
	rootDir := in.Root
	if rootDir == "" {
		rootDir = "."
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return ForkSetupResult{}, fmt.Errorf("setup fork: open %s: %w", rootDir, err)
	}

	defer func() { _ = root.Close() }()

	templates, err := loadForkTemplates(root, in.Fork)
	if err != nil {
		return ForkSetupResult{}, err
	}

	files, steps, err := domain.RenderForkFiles(in.Fork, templates)
	if err != nil {
		return ForkSetupResult{}, err
	}

	res := ForkSetupResult{
		Placeholders: domain.FindForkPlaceholders(files),
		Steps:        steps,
		DryRun:       in.DryRun,
	}

	for _, file := range files {
		rel := filepath.FromSlash(file.Path)

		_, statErr := root.Lstat(rel)
		if statErr == nil && !in.Force {
			res.Conflicts = append(res.Conflicts, file.Path)

			continue
		}

		res.Written = append(res.Written, file.Path)
	}

	if len(res.Conflicts) > 0 {
		return res, fmt.Errorf("setup fork: %d existing file(s) would be overwritten (pass --force to replace): %w", len(res.Conflicts), errs.ErrValidation)
	}

	if in.DryRun {
		return res, nil
	}

	for _, file := range files {
		if err := writeForkFile(root, file.Path, file.Content); err != nil {
			return res, err
		}
	}

	return res, nil
}

func loadForkTemplates(root *os.Root, in domain.ForkInput) (map[string]string, error) {
	if in.Forge != "forgejo" {
		return map[string]string{}, nil
	}

	paths := []string{
		domain.ForkTemplateSignerImage,
		domain.ForkTemplateSelfRelease,
		domain.ForkTemplateSelfRuntime,
	}
	if in.KanikoImageRepository != "" {
		paths = append(paths, domain.ForkTemplateKanikoJob)
	}

	out := make(map[string]string, len(paths))
	for _, p := range paths {
		data, err := root.ReadFile(filepath.FromSlash(p))
		if err != nil {
			return nil, fmt.Errorf("setup fork: read %s (run inside a forge-ci checkout): %w", p, errs.ErrMissingInput)
		}

		out[p] = string(data)
	}

	return out, nil
}

func writeForkFile(root *os.Root, relSlash, content string) error {
	rel := filepath.FromSlash(relSlash)
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("setup fork: mkdir %s: %w", dir, err)
		}
	}

	if err := root.WriteFile(rel, []byte(content), 0o644); err != nil {
		return fmt.Errorf("setup fork: write %s: %w", relSlash, err)
	}

	return nil
}
