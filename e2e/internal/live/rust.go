// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// RustImagePaths is the consumer contract, independent of the producer's
// plan. The worker image carries a second executable, not a fourth image.
func RustImagePaths() map[string][]string {
	return map[string][]string{
		"worker":         {"worker", "usr/local/bin/key-tool"},
		"api-service":    {"api-service"},
		"load-generator": {"usr/local/bin/load-generator"},
	}
}

func rustBinary(file string) string {
	return "linux-amd64/" + path.Base(file) + "-linux-amd64"
}

const rustArchiveLimit = 256 << 20

func rustFiles() map[string]int64 {
	files := map[string]int64{"receipt.json": 16 << 10}
	for role, paths := range RustImagePaths() {
		files[role+"-image.json"] = 16 << 10
		for _, file := range paths {
			files[rustBinary(file)] = rustArchiveLimit
		}
	}

	return files
}

// ReadRustArchive accepts both native artifact layouts without extracting
// untrusted paths or executing downloaded binaries.
func ReadRustArchive(body []byte, commit string) (map[string][]byte, error) {
	files, err := ReadArtifactZip(body, "development-artifacts/", rustFiles(), rustArchiveLimit)
	if err != nil {
		return nil, err
	}
	if err := VerifyRustReceipt(files, commit); err != nil {
		return nil, err
	}

	return files, nil
}

// ReadArtifactZip limits both individual files and the entire archive.
// Optional names must also appear in the allowlist with a size limit.
func ReadArtifactZip(body []byte, optionalPrefix string, want map[string]int64, remaining int64, optional ...string) (map[string][]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(want))
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(entry.Name, optionalPrefix)
		limit, ok := want[name]
		if !ok || files[name] != nil {
			return nil, fmt.Errorf("unexpected or duplicate artifact %q: %w", entry.Name, ErrVerification)
		}
		data, err := readArtifactEntry(entry, min(limit, remaining))
		if err != nil {
			return nil, err
		}
		files[name] = data
		remaining -= int64(len(data))
	}
	for name := range want {
		if files[name] == nil && !slices.Contains(optional, name) {
			return nil, fmt.Errorf("missing artifact %q: %w", name, ErrVerification)
		}
	}

	return files, nil
}

func readArtifactEntry(entry *zip.File, limit int64) ([]byte, error) {
	if !entry.Mode().IsRegular() {
		return nil, fmt.Errorf("non-regular artifact %q: %w", entry.Name, ErrVerification)
	}
	stream, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	data, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, fmt.Errorf("invalid artifact size for %q: %w", entry.Name, ErrVerification)
	}

	return data, nil
}

// VerifyRustReceipt checks every expected file against an independent hash.
func VerifyRustReceipt(files map[string][]byte, commit string) error {
	var receipt struct {
		Source  string            `json:"sourceSHA"`
		Version string            `json:"version"`
		Files   map[string]string `json:"files"`
	}
	if err := json.Unmarshal(files["receipt.json"], &receipt); err != nil {
		return fmt.Errorf("decode receipt: %w", err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`).MatchString(commit) || receipt.Source != commit || receipt.Version != "0.1.0-dev."+commit[:12] {
		return fmt.Errorf("receipt source or version mismatch for %s: %w", commit, ErrVerification)
	}

	return verifyRustFiles(files, receipt.Files)
}

func verifyRustFiles(files map[string][]byte, sums map[string]string) error {
	want := rustFiles()
	if len(files) != len(want) || len(sums) != len(want)-1 {
		return fmt.Errorf("wrong Rust artifact inventory: %w", ErrVerification)
	}
	delete(want, "receipt.json")
	for name := range want {
		data := files[name]
		if len(data) == 0 || sums[name] != fmt.Sprintf("%x", sha256.Sum256(data)) {
			return fmt.Errorf("receipt hash mismatch for %s: %w", name, ErrVerification)
		}
		if strings.HasPrefix(name, "linux-amd64/") {
			if err := VerifyStaticAMD64(data); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	}

	return nil
}

// VerifyRustRegistry takes the files validated by ReadRustArchive.
// It follows only references in the scratch project's
// repository. The development producer must publish by digest alone.
func VerifyRustRegistry(files map[string][]byte, commit string, repo name.Repository, opts ...remote.Option) (map[v1.Hash]string, error) {
	seen := map[v1.Hash]string{}
	for role := range RustImagePaths() {
		var record struct {
			Source   string  `json:"sourceSHA"`
			Repo     string  `json:"imageRef"`
			Platform string  `json:"platform"`
			Digest   v1.Hash `json:"digest"`
		}
		if err := json.Unmarshal(files[role+"-image.json"], &record); err != nil {
			return nil, err
		}
		if record.Source != commit || record.Repo != repo.Name() || record.Platform != "linux/amd64" || seen[record.Digest] != "" {
			return nil, fmt.Errorf("unexpected or repeated %s image record: %w", role, ErrVerification)
		}
		if record.Digest.Algorithm != "sha256" {
			return nil, fmt.Errorf("invalid %s digest: %w", role, ErrVerification)
		}
		seen[record.Digest] = role
		if err := verifyRustDigest(files, role, commit, repo, record.Digest, opts); err != nil {
			return nil, err
		}
	}
	if err := verifyTagless(repo, opts); err != nil {
		return nil, err
	}

	return seen, nil
}

func verifyTagless(repo name.Repository, opts []remote.Option) error {
	tags, err := remote.List(repo, opts...)
	if err != nil {
		return err
	}
	if len(tags) != 0 {
		return fmt.Errorf("development published %d tags: %w", len(tags), ErrVerification)
	}

	return nil
}

func verifyRustDigest(files map[string][]byte, role, commit string, repo name.Repository, hash v1.Hash, opts []remote.Option) error {
	img, err := remote.Image(repo.Digest(hash.String()), opts...)
	if err != nil {
		return err
	}
	actual, err := img.Digest()
	if err != nil || actual != hash {
		return fmt.Errorf("unexpected %s digest %s: %w", role, actual, ErrVerification)
	}
	config, err := img.ConfigFile()
	if err != nil {
		return err
	}
	labels := config.Config.Labels
	if config.OS != "linux" || config.Architecture != "amd64" || labels["org.opencontainers.image.revision"] != commit || labels["org.opencontainers.image.version"] != "v0.1.0-dev."+commit[:12] {
		return fmt.Errorf("unexpected %s image platform or source labels: %w", role, ErrVerification)
	}
	stream := mutate.Extract(img)
	defer func() { _ = stream.Close() }()

	hashes, err := ScratchExecutables(stream)
	if err != nil {
		return err
	}

	return VerifyRustImage(files, role, hashes)
}

// ScratchExecutables hashes the complete executable-only scratch filesystem.
func ScratchExecutables(stream io.Reader) (map[string]string, error) {
	bounded := &io.LimitedReader{R: stream, N: rustArchiveLimit + 1}
	reader := tar.NewReader(bounded)
	hashes := map[string]string{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		file := strings.TrimPrefix(header.Name, "/")
		if header.Typeflag != tar.TypeReg || header.Mode&0o111 == 0 || hashes[file] != "" {
			return nil, fmt.Errorf("unexpected scratch image entry %s: %w", file, ErrVerification)
		}
		hash := sha256.New()
		if _, err = io.CopyN(hash, reader, header.Size); err != nil {
			return nil, err
		}
		hashes[file] = hex.EncodeToString(hash.Sum(nil))
	}

	if bounded.N == 0 {
		return nil, fmt.Errorf("oversized image: %w", ErrVerification)
	}

	return hashes, nil
}

// VerifyStaticAMD64 rejects binaries that require a loader absent from scratch.
func VerifyStaticAMD64(data []byte) error {
	return VerifyStaticELF(data, elf.EM_X86_64)
}

// VerifyStaticELF inspects a downloaded executable without running it.
func VerifyStaticELF(data []byte, machine elf.Machine) error {
	image, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer func() { _ = image.Close() }()
	if image.Class != elf.ELFCLASS64 || image.Machine != machine || (image.Type != elf.ET_EXEC && image.Type != elf.ET_DYN) {
		return fmt.Errorf("expected 64-bit executable for %s: %w", machine, ErrVerification)
	}
	for _, program := range image.Progs {
		if program.Type == elf.PT_INTERP {
			return fmt.Errorf("requires dynamic loader: %w", ErrVerification)
		}
	}

	return nil
}

// VerifyRustImage compares hashes observed in a runtime image with the
// independently downloaded executable bytes, not a producer-provided digest.
func VerifyRustImage(files map[string][]byte, role string, hashes map[string]string) error {
	paths, ok := RustImagePaths()[role]
	if !ok {
		return fmt.Errorf("unexpected role %q: %w", role, ErrVerification)
	}
	want := make(map[string]string, len(paths))
	for _, file := range paths {
		data := files[rustBinary(file)]
		if len(data) == 0 {
			return fmt.Errorf("missing binary %s: %w", file, ErrVerification)
		}
		want[file] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	if !maps.Equal(want, hashes) {
		return fmt.Errorf("image %s differs from delivered executables: %w", role, ErrVerification)
	}

	return nil
}
