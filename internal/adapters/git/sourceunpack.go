// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package git

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// UnpackHostedSource verifies the exact received bytes before materializing
// source. It does not interpret toolchain lock contents or run build tools.
func UnpackHostedSource(ctx context.Context, planPath, expectedSHA, bundlePath, lockPath, destination string) (build.HostedMacOSPlan, error) {
	if err := ctx.Err(); err != nil {
		return build.HostedMacOSPlan{}, err
	}

	planBytes, err := readBundleInput(planPath, 16<<10)
	if err != nil {
		return build.HostedMacOSPlan{}, fmt.Errorf("read plan: %w", err)
	}

	plan, err := build.VerifyHostedMacOSPlan(planBytes, expectedSHA)
	if err != nil {
		return build.HostedMacOSPlan{}, err
	}

	lock, err := readBundleInput(lockPath, 1<<20)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(lock)) != plan.Request.ToolchainLockSHA256 {
		return build.HostedMacOSPlan{}, fmt.Errorf("toolchain lock SHA-256 mismatch or unreadable input: %w", errs.ErrValidation)
	}

	bundle, err := readBundleInput(bundlePath, sourceBundleLimit)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(bundle)) != plan.Request.BundleSHA256 {
		return build.HostedMacOSPlan{}, fmt.Errorf("source bundle SHA-256 mismatch or unreadable input: %w", errs.ErrValidation)
	}

	if err := walkSourceTar(ctx, bundle, plan.Request.SourceCommit, nil); err != nil {
		return build.HostedMacOSPlan{}, err
	}

	if err := extractHostedSource(ctx, bundle, plan.Request.SourceCommit, destination); err != nil {
		return build.HostedMacOSPlan{}, err
	}

	return plan, nil
}

func readBundleInput(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("input is not a bounded regular file: %w", errs.ErrValidation)
	}

	file, err := cliio.OpenRegularNoFollow(name)
	if err != nil {
		return nil, err
	}

	defer func() { _ = file.Close() }()

	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if len(body) == 0 || int64(len(body)) > limit {
		return nil, fmt.Errorf("input is empty or over its size limit: %w", errs.ErrValidation)
	}

	return body, err
}

func walkSourceTar(ctx context.Context, bundle []byte, commit string, visit func(*tar.Header, io.Reader) error) error {
	raw := bytes.NewReader(bundle)
	reader := tar.NewReader(raw)

	meta, err := reader.Next()
	if err != nil || meta.Typeflag != tar.TypeXGlobalHeader || len(meta.PAXRecords) != 1 || meta.PAXRecords["comment"] != commit {
		return fmt.Errorf("bundle is missing the exact Git archive commit marker: %w", errs.ErrValidation)
	}

	state := archiveState{seen: make(map[string]bool), directories: make(map[string]bool), budget: sourceBundleLimit}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if state.regular == 0 || len(bytes.Trim(bundle[len(bundle)-raw.Len():], "\x00")) != 0 {
				return fmt.Errorf("empty source archive or extra data after its end: %w", errs.ErrValidation)
			}

			return nil
		}

		if err != nil {
			return fmt.Errorf("read source archive: %w", err)
		}

		if err := state.admit(header); err != nil {
			return err
		}

		if visit != nil {
			if err := visit(header, reader); err != nil {
				return err
			}
		}
	}
}

func validSourcePath(name string) bool {
	if name == sourceDirectory {
		return true
	}

	if !strings.HasPrefix(name, "source/") || len(name) > 1024 || !fs.ValidPath(name) || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "\\:") || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}

	for segment := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(segment, ".git") || strings.EqualFold(segment, ".forge-ci-build") {
			return false
		}
	}

	return true
}

func extractHostedSource(ctx context.Context, bundle []byte, commit, destination string) (failure error) {
	if destination == "" {
		return fmt.Errorf("destination must name a new directory: %w", errs.ErrUsage)
	}

	parent, err := os.OpenRoot(filepath.Dir(destination))
	if err != nil {
		return err
	}

	defer func() { _ = parent.Close() }()

	name := filepath.Base(destination)
	if err := parent.Mkdir(name, 0o700); err != nil {
		return fmt.Errorf("create new source destination: %w", err)
	}

	defer func() {
		if failure != nil {
			failure = errors.Join(failure, parent.RemoveAll(name))
		}
	}()

	root, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}

	defer func() { _ = root.Close() }()

	return walkSourceTar(ctx, bundle, commit, func(header *tar.Header, body io.Reader) error {
		path := strings.TrimSuffix(header.Name, "/")
		if header.Typeflag == tar.TypeDir {
			return root.Mkdir(path, 0o700)
		}

		mode := fs.FileMode(0o600)
		if header.Mode&0o100 != 0 {
			mode = 0o700
		}

		file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}

		_, err = io.Copy(file, body)

		return errors.Join(err, file.Close())
	})
}

type archiveState struct {
	seen, directories map[string]bool
	budget            int64
	regular           int
}

func (s *archiveState) admit(header *tar.Header) error {
	name := strings.TrimSuffix(header.Name, "/")
	if err := s.checkMember(header, name); err != nil {
		return err
	}

	s.budget -= header.Size
	key := strings.ToLower(name)
	duplicate := s.seen[key]
	parent := filepath.ToSlash(filepath.Dir(name))

	isDir := header.Typeflag == tar.TypeDir
	if duplicate || (name == sourceDirectory && !isDir) || (name != sourceDirectory && !s.directories[parent]) {
		return fmt.Errorf("archive entry duplicates a path or lacks its parent directory: %w", errs.ErrValidation)
	}

	s.seen[key] = true

	if isDir {
		s.directories[name] = true
	} else {
		s.regular++
	}

	return nil
}
func (s *archiveState) checkMember(header *tar.Header, name string) error {
	if len(s.seen) == 10000 || !validSourcePath(name) || (header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir) || header.Linkname != "" ||
		header.Size < 0 || header.Size > s.budget || (header.Typeflag == tar.TypeDir && header.Size != 0) {
		return fmt.Errorf("unsupported archive member or entry limit exceeded: %w", errs.ErrValidation)
	}

	for key := range header.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return fmt.Errorf("sparse source archive members are unsupported: %w", errs.ErrValidation)
		}
	}

	return nil
}
