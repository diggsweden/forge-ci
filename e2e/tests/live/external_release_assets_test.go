// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// dual-linux-cdx requires these signed products independently of the
// producer's manifest. Inspect the downloaded files without executing them.
func checkDualLinuxGoAssets(files fs.FS, command, bundle string) error {
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		name := command + "-linux-" + arch
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		if err := live.VerifyStaticELF(data, machine); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	archive, err := fs.ReadFile(files, bundle)
	if err != nil {
		return err
	}
	member := command + ".cdx.json"
	document, err := archivedFile(archive, member, 1<<20)
	if err != nil {
		return fmt.Errorf("%s in %s: %w", member, bundle, err)
	}
	var bom struct {
		Format string `json:"bomFormat"`
	}
	if json.Unmarshal(document, &bom) != nil || bom.Format != "CycloneDX" {
		return fmt.Errorf("%s: expected CycloneDX JSON: %w", member, live.ErrVerification)
	}

	return nil
}

func TestOfflineExternalGoAssets(t *testing.T) {
	const bundle = "scratch-0.1.0-rc.1-sboms.tar.gz"
	image := func(machine elf.Machine) *fstest.MapFile {
		header := elf.Header64{
			Ident: [16]byte{0x7f, 'E', 'L', 'F', 2, 1, 1},
			Type:  uint16(elf.ET_EXEC), Machine: uint16(machine), Version: 1,
		}
		data, err := binary.Append(nil, binary.LittleEndian, header)
		if err != nil {
			t.Fatal(err)
		}

		return &fstest.MapFile{Data: data}
	}
	sbom := func(name string) *fstest.MapFile {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		const body = `{"bomFormat":"CycloneDX"}`
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}

		return &fstest.MapFile{Data: buf.Bytes()}
	}
	files := fstest.MapFS{
		"tool-linux-amd64": image(elf.EM_X86_64),
		"tool-linux-arm64": image(elf.EM_AARCH64),
		bundle:             sbom("tool.cdx.json"),
	}
	if err := checkDualLinuxGoAssets(files, "tool", bundle); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		file *fstest.MapFile
		want string
	}{
		{"tool-linux-amd64", nil, "tool-linux-amd64"},
		{"tool-linux-arm64", files["tool-linux-amd64"], "EM_AARCH64"},
		{bundle, nil, bundle},
		{bundle, sbom("other.cdx.json"), "tool.cdx.json"},
	} {
		original := files[tc.name]
		delete(files, tc.name)
		if tc.file != nil {
			files[tc.name] = tc.file
		}
		if err := checkDualLinuxGoAssets(files, "tool", bundle); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want error mentioning %s", tc.name, err, tc.want)
		}
		files[tc.name] = original
	}
}
