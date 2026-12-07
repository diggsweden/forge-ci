// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"io"
	"regexp"
	"strings"
)

type hostedSmokeTarget struct {
	label, arch, kernel string
	version             *regexp.Regexp
	cpu                 macho.Cpu
}

var (
	macOS15Version     = regexp.MustCompile(`^15\.[0-9]+(?:\.[0-9]+)?\n$`)
	hostedSmokeTargets = map[string]hostedSmokeTarget{
		"darwin/arm64": {"macos-15", "arm64", "Darwin", macOS15Version, macho.CpuArm64},
		"darwin/amd64": {"macos-15-intel", "x86_64", "Darwin", macOS15Version, macho.CpuAmd64},
		"linux/amd64":  {"ubuntu-latest", "x86_64", "Linux", regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\n$`), 0},
	}
)

func verifyHostedEvidence(archive []byte, receipt HostedSmokeReceipt) (string, error) {
	profile, ok := hostedSmokeTargets[receipt.Target]
	if !ok || len(archive) > hostedArchiveLimit {
		return "", fmt.Errorf("unsupported smoke target or oversized ZIP: %w", errs.ErrValidation)
	}

	files, err := readSmokeFiles(archive)
	if err != nil {
		return "", err
	}

	prefix := fmt.Sprintf("request=%s\nrun=%d\nattempt=1\ncommit=%s\nhosting=github-hosted\narch=%s\nkernel=%s\nversion=",
		receipt.RequestID, receipt.RunID, receipt.Commit, profile.arch, profile.kernel)

	version, ok := strings.CutPrefix(string(files["runner.txt"]), prefix)
	if !ok || !profile.version.MatchString(version) || string(files["payload.txt"]) != "forge-ci hosted artifact smoke\n" {
		return "", fmt.Errorf("smoke evidence does not match the authorized run, platform or expected stdout: %w", errs.ErrValidation)
	}

	if !matchesHostedExecutable(files["smoke"], profile) {
		return "", fmt.Errorf("smoke binary does not match the requested executable format and architecture: %w", errs.ErrValidation)
	}

	return fmt.Sprintf("%x", sha256.Sum256(files["smoke"])), nil
}

func matchesHostedExecutable(body []byte, profile hostedSmokeTarget) bool {
	if profile.kernel == "Linux" {
		if len(body) < 64 || string(body[:4]) != elf.ELFMAG || body[4] != byte(elf.ELFCLASS64) || body[5] != byte(elf.ELFDATA2LSB) {
			return false
		}

		kind := elf.Type(binary.LittleEndian.Uint16(body[16:]))

		return elf.Machine(binary.LittleEndian.Uint16(body[18:])) == elf.EM_X86_64 &&
			(kind == elf.ET_EXEC || kind == elf.ET_DYN) && binary.LittleEndian.Uint64(body[24:]) != 0
	}

	read := binary.LittleEndian.Uint32

	return len(body) >= 32 && read(body) == macho.Magic64 && macho.Cpu(read(body[4:])) == profile.cpu && macho.Type(read(body[12:])) == macho.TypeExec
}

func readSmokeFiles(archive []byte) (map[string][]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) != 3 {
		return nil, fmt.Errorf("expected a ZIP containing exactly three smoke evidence files: %w", errs.ErrValidation)
	}

	files := make(map[string][]byte, len(z.File))
	budget := int64(hostedArchiveLimit)

	for _, entry := range z.File {
		_, duplicate := files[entry.Name]
		if duplicate || !entry.Mode().IsRegular() || entry.UncompressedSize64 > uint64(budget) ||
			(entry.Name != "runner.txt" && entry.Name != "payload.txt" && entry.Name != "smoke") {
			return nil, fmt.Errorf("unexpected, duplicate or oversized smoke ZIP entry: %w", errs.ErrValidation)
		}

		f, err := entry.Open()
		if err != nil {
			return nil, fmt.Errorf("could not open smoke ZIP entry: %w", errs.ErrValidation)
		}

		data, readErr := io.ReadAll(io.LimitReader(f, budget+1))
		if errors.Join(readErr, f.Close()) != nil || int64(len(data)) > budget || uint64(len(data)) != entry.UncompressedSize64 {
			return nil, fmt.Errorf("smoke ZIP entry failed its size or integrity check: %w", errs.ErrValidation)
		}

		budget -= int64(len(data))
		files[entry.Name] = data
	}

	return files, nil
}
