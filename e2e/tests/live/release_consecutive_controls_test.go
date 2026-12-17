// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineConsecutiveRelease_ChecksumControls(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to check the signed delivery fixture")
	}
	if _, err := exec.LookPath("cosign"); err != nil {
		t.Skip("cosign is required to exercise the signed delivery fixture")
	}
	keys, dir := ephemeralSigningDir(t), t.TempDir()
	signDelivery(t, binary, dir, keys, strings.Repeat("a", 40))
	verifyDelivery(workContext(t), t, dir, keys)
	checkChecksumRejections(t, dir, filepath.Join(keys, "cosign.pub"), filepath.Join(ephemeralSigningDir(t), "cosign.pub"))
}
