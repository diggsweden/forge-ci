// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
	"io"
	"os"
	"path/filepath"

	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
)

const (
	sourceDirectory = "source"
)

const sourceBundleLimit = 64 << 20

// SourceBundleReceipt identifies the commit and digest of a locally packed source tree.
type SourceBundleReceipt struct {
	Commit string `json:"source_commit"`
	Path   string `json:"bundle_path"`
	SHA256 string `json:"bundle_sha256"`
	Bytes  int64  `json:"bundle_bytes"`
}

// PackSourceBundle exports committed source only into a private, bounded tar.
// It applies Git's archive attributes and never uploads or fetches anything.
func (r *Repo) PackSourceBundle(ctx context.Context, commit, dest string) (SourceBundleReceipt, error) {
	if r.Dir == "" || dest == "" || !domaingit.ValidCommitSHA(commit) {
		return SourceBundleReceipt{}, fmt.Errorf("supply the checkout root, full lowercase commit SHA and output file: %w", errs.ErrUsage)
	}

	if err := ctx.Err(); err != nil {
		return SourceBundleReceipt{}, err
	}

	if err := r.validateBundleTree(ctx, commit); err != nil {
		return SourceBundleReceipt{}, err
	}

	return r.writeSourceBundle(ctx, commit, dest)
}

func (r *Repo) writeSourceBundle(ctx context.Context, commit, dest string) (SourceBundleReceipt, error) {
	file, err := os.CreateTemp(filepath.Dir(dest), ".forge-ci-source-*")
	if err != nil {
		return SourceBundleReceipt{}, fmt.Errorf("stage source bundle: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()

	hash := sha256.New()
	bounded := &bundleLimit{out: io.MultiWriter(file, hash), left: sourceBundleLimit}

	archiveErr := r.bundleGit(ctx, bounded, "archive", "--format=tar", "--prefix=source/", commit)
	if err := errors.Join(archiveErr, file.Close(), ctx.Err()); err != nil {
		return SourceBundleReceipt{}, err
	}

	if err := os.Link(file.Name(), dest); err != nil {
		return SourceBundleReceipt{}, fmt.Errorf("publish source bundle without overwriting destination: %w", err)
	}

	return SourceBundleReceipt{Commit: commit, Path: dest, SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: sourceBundleLimit - bounded.left}, nil
}

func (r *Repo) bundleGit(ctx context.Context, output *bundleLimit, args ...string) error {
	err := r.readLocalObjects(ctx, output, args)
	if output.overflow {
		return errors.Join(err, fmt.Errorf("source bundle exceeds its tree or archive size limit: %w", errs.ErrValidation))
	}

	return errors.Join(ctx.Err(), err)
}

func (r *Repo) readLocalObjects(ctx context.Context, output io.Writer, args []string) error {
	bin := r.binary()
	cmd := safeexec.Command(ctx, bin, args...)
	cmd.Dir = r.Dir
	// Ambient Git routing and replacement objects must not change the tree.
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}

	cmd.Env = append(cmd.Env, noLazyFetch, "GIT_NO_REPLACE_OBJECTS=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_PROTOCOL_FROM_USER=0", "GIT_ALLOW_PROTOCOL=")

	cmd.Stdout = output

	return safeexec.WrapError(cmd.Run(), bin, firstGitArg(args))
}

type bundleLimit struct {
	out      io.Writer
	left     int64
	overflow bool
}

func (w *bundleLimit) Write(p []byte) (int, error) {
	if int64(len(p)) > w.left {
		w.overflow = true

		return 0, errs.ErrValidation
	}

	n, err := w.out.Write(p)
	w.left -= int64(n)

	return n, err
}

func (r *Repo) validateBundleTree(ctx context.Context, commit string) error {
	var info bytes.Buffer
	if err := r.bundleGit(ctx, &bundleLimit{out: &info, left: 1024}, "rev-parse", "--is-inside-work-tree", "--show-prefix"); err != nil || info.String() != "true\n\n" {
		return fmt.Errorf("--repo-root must be a Git checkout root: %w", errs.ErrValidation)
	}

	info.Reset()

	if err := r.bundleGit(ctx, &bundleLimit{out: &info, left: 1024}, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}"); err != nil || info.String() != commit+"\n" {
		return fmt.Errorf("exact commit object is not available locally: %w", errs.ErrValidation)
	}

	info.Reset()

	if err := r.bundleGit(ctx, &bundleLimit{out: &info, left: 1024}, "cat-file", "-t", commit); err != nil || info.String() != "commit\n" {
		return fmt.Errorf("exact commit object is not available locally: %w", errs.ErrValidation)
	}

	info.Reset()

	if err := r.bundleGit(ctx, &bundleLimit{out: &info, left: 4 << 20}, "ls-tree", "-rz", "--full-tree", commit); err != nil {
		return err
	}

	for record := range strings.SplitSeq(info.String(), "\x00") {
		if record == "" {
			continue
		}

		metadata, _, ok := strings.Cut(record, "\t")

		mode, _, _ := strings.Cut(metadata, " ")
		if !ok || (mode != "100644" && mode != "100755") {
			return fmt.Errorf("source bundle requires regular tracked files; links and submodules are unsupported: %w", errs.ErrValidation)
		}
	}

	return nil
}
