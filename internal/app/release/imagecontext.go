// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// GoReleaserImageContextInput names the GoReleaser build whose Linux binaries
// a release image copies, the dist directory GoReleaser wrote its
// artifacts.json to, and the image build context to stage them in.
type GoReleaserImageContextInput struct {
	DistDir   string
	Build     string
	OutputDir string
}

// goReleaserBinary is the part of a GoReleaser artifacts.json entry that
// says which build wrote a binary, for which platform, and under what name.
type goReleaserBinary struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Goos   string `json:"goos"`
	Goarch string `json:"goarch"`
	Type   string `json:"type"`
	Extra  struct {
		ID     string `json:"ID"`
		Binary string `json:"Binary"`
	} `json:"extra"`
}

var goarchPattern = regexp.MustCompile(`^[a-z0-9]+$`)

// StageGoReleaserImageContext copies each Linux binary of one GoReleaser
// build into an image build context, at the path build-go writes its binaries
// to and a Containerfile picks by TARGETARCH:
// <output>/dist/linux-<arch>/<binary>-linux-<arch>. GoReleaser's artifacts.json
// says which file each is, so no directory name of GoReleaser's (amd64_v1,
// arm64_v8.0) is guessed. A build without a Linux binary, two binaries of one
// architecture, and an output directory that is not empty are refused. It
// returns the staged paths, relative to the output directory.
func StageGoReleaserImageContext(in GoReleaserImageContextInput) ([]string, error) {
	if in.Build == "" || in.DistDir == "" || in.OutputDir == "" {
		return nil, fmt.Errorf("image context: the GoReleaser build, its dist directory and the output directory are required: %w", errs.ErrUsage)
	}

	binaries, err := goReleaserLinuxBinaries(in.DistDir, in.Build)
	if err != nil {
		return nil, err
	}

	if entries, err := os.ReadDir(in.OutputDir); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("image context: %s is not empty: %w", in.OutputDir, errs.ErrUsage)
	}

	staged := make([]string, 0, len(binaries))

	for _, binary := range binaries {
		name := binary.Extra.Binary
		if name == "" {
			name = binary.Name
		}

		rel := filepath.Join("dist", "linux-"+binary.Goarch, name+"-linux-"+binary.Goarch)
		if err := copyExecutable(binary.Path, filepath.Join(in.OutputDir, rel)); err != nil {
			return nil, err
		}

		staged = append(staged, filepath.ToSlash(rel))
	}

	return staged, nil
}

// goReleaserLinuxBinaries reads the Linux binaries of build from
// <distDir>/artifacts.json, one per architecture, each inside distDir.
func goReleaserLinuxBinaries(distDir, build string) ([]goReleaserBinary, error) {
	index := filepath.Join(distDir, "artifacts.json")

	body, err := os.ReadFile(index) //nolint:gosec // G304: the GoReleaser dist directory the caller named.
	if err != nil {
		return nil, fmt.Errorf("read GoReleaser artifacts %s: %w", index, err)
	}

	var artifacts []goReleaserBinary
	if err := json.Unmarshal(body, &artifacts); err != nil {
		return nil, fmt.Errorf("parse GoReleaser artifacts %s: %w: %w", index, err, errs.ErrInvalidConfig)
	}

	root, err := filepath.Abs(distDir)
	if err != nil {
		return nil, err
	}

	var binaries []goReleaserBinary

	seen := map[string]bool{}

	for _, artifact := range artifacts {
		if artifact.Type != "Binary" || artifact.Goos != "linux" || artifact.Extra.ID != build {
			continue
		}

		if err := admitGoReleaserBinary(artifact, root); err != nil {
			return nil, err
		}

		if seen[artifact.Goarch] {
			return nil, fmt.Errorf("GoReleaser build %q has more than one linux/%s binary; an image context takes one per architecture: %w",
				build, artifact.Goarch, errs.ErrInvalidConfig)
		}

		seen[artifact.Goarch] = true
		binaries = append(binaries, artifact)
	}

	if len(binaries) == 0 {
		return nil, fmt.Errorf("GoReleaser build %q has no linux binary in %s: name the id of the build the image copies: %w", build, index, errs.ErrInvalidConfig)
	}

	slices.SortFunc(binaries, func(a, b goReleaserBinary) int { return strings.Compare(a.Goarch, b.Goarch) })

	return binaries, nil
}

// admitGoReleaserBinary refuses an entry whose architecture or name could
// leave the context's layout, or whose file is outside the dist directory.
func admitGoReleaserBinary(artifact goReleaserBinary, root string) error {
	name := artifact.Extra.Binary
	if name == "" {
		name = artifact.Name
	}

	if !goarchPattern.MatchString(artifact.Goarch) || name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return fmt.Errorf("GoReleaser binary %q (%s) has no plain name and architecture: %w", artifact.Path, artifact.Goarch, errs.ErrInvalidConfig)
	}

	path, err := filepath.Abs(artifact.Path)
	if err != nil {
		return err
	}

	if rel, err := filepath.Rel(root, path); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("GoReleaser binary %s is outside its dist directory %s: %w", artifact.Path, root, errs.ErrInvalidConfig)
	}

	return nil
}

// copyExecutable copies the regular file src to dst, creating its directory,
// and makes it executable.
func copyExecutable(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("image context: %w", err)
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("image context: %s is not a regular file: %w", src, errs.ErrInvalidConfig)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil { //nolint:gosec // G301: a public image build context.
		return err
	}

	in, err := os.Open(src) //nolint:gosec // G304: a binary GoReleaser's artifacts.json names inside the dist directory.
	if err != nil {
		return err
	}

	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) //nolint:gosec // G302/G304: an executable in the image build context the caller named.
	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()

		return err
	}

	return out.Close()
}
