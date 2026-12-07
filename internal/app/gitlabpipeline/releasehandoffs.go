// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlabpipeline

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// The hand-off directories the release child's family jobs leave in the
// project directory, each prefix followed by the family: a version job's
// patch, a build job's dist/ and image-context/, an SBOM job's dist/.
const (
	handoffVersion = "_release-bump-"
	handoffBuild   = "_release-build-"
	handoffSBOM    = "_release-sbom-"
)

// The trees of the release files job a family's hand-off is gathered into.
const (
	treeDist         = "dist"
	treeImageContext = "image-context"
)

// ReleaseHandoff is a tree a family job handed on and the tree of the
// release files job it is laid into.
type ReleaseHandoff struct {
	// Tree is dist or image-context.
	Tree string
	// Path is the hand-off's tree, under the project directory.
	Path string
}

// GatherHandoffs holds the build and SBOM hand-offs under root, the project
// directory, to the plan: each planned build and SBOM job must have handed
// a directory on, and no other family's job may have, so a child that
// diverged from the plan cannot skip a build or an SBOM. It returns the
// trees the release files job gathers, in the plan's family order: each
// build's dist/ and image-context/, and each SBOM job's dist/.
func (f ReleaseFamilies) GatherHandoffs(root string) ([]ReleaseHandoff, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		name := entry.Name()
		if family, ok := strings.CutPrefix(name, handoffBuild); ok && !slices.Contains(f.Build, family) {
			return nil, fmt.Errorf("%q handed files on, but the plan does not run it: %w", buildJobName(family), errs.ErrValidation)
		}

		if family, ok := strings.CutPrefix(name, handoffSBOM); ok && !slices.Contains(f.SBOM, family) {
			return nil, fmt.Errorf("%q handed files on, but the plan does not run it: %w", sbomJobName(family), errs.ErrValidation)
		}
	}

	var handoffs []ReleaseHandoff

	for _, family := range f.Build {
		dir := filepath.Join(root, handoffBuild+family)
		if err := requireHandoffDir(dir, buildJobName(family)); err != nil {
			return nil, err
		}

		handoffs = append(handoffs, ReleaseHandoff{treeDist, filepath.Join(dir, treeDist)}, ReleaseHandoff{treeImageContext, filepath.Join(dir, treeImageContext)})
	}

	for _, family := range f.SBOM {
		dir := filepath.Join(root, handoffSBOM+family)
		if err := requireHandoffDir(dir, sbomJobName(family)); err != nil {
			return nil, err
		}

		handoffs = append(handoffs, ReleaseHandoff{treeDist, filepath.Join(dir, treeDist)})
	}

	return handoffs, nil
}

// VersionHandoffs are the hand-off directories under root of the plan's
// version jobs that handed one on, in the plan's family order; a hand-off
// of a family the plan bumps nothing of, or one that is a link or a file as
// GatherHandoffs refuses them, is refused. The release commit's
// version bump holds each patch to its job's digest and to the plan.
func (f ReleaseFamilies) VersionHandoffs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		if family, ok := strings.CutPrefix(entry.Name(), handoffVersion); ok && !slices.Contains(f.Version, family) {
			return nil, fmt.Errorf("%q handed files on, but the plan does not run it: %w", versionJobName(family), errs.ErrValidation)
		}
	}

	var dirs []string

	for _, family := range f.Version {
		dir := filepath.Join(root, handoffVersion+family)

		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}

		if !info.IsDir() {
			return nil, fmt.Errorf("%q handed on %s, which is not a directory of its own: %w", versionJobName(family), dir, errs.ErrValidation)
		}

		dirs = append(dirs, dir)
	}

	return dirs, nil
}

// requireHandoffDir refuses a planned job's hand-off that is not a
// directory of its own: absent, a link or a file.
func requireHandoffDir(dir, job string) error {
	info, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err != nil || !info.IsDir() {
		return fmt.Errorf("the plan runs %q, which handed nothing on: %w", job, errs.ErrValidation)
	}

	return nil
}
