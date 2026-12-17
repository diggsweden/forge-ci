// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCosignFailureDiagnostics(t *testing.T) {
	dir := t.TempDir()
	const tool = `#!/bin/sh
echo "untrusted output"
echo "failed to verify signature: untrusted diagnostic" >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "cosign"), []byte(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx := t.Context()
	blob := VerifyCosignBlob(ctx, "artifact", "bundle", "key")
	for _, err := range []error{
		blob,
		VerifyCosignBlobKeyless(ctx, "artifact", "bundle", "issuer", "identity", ""),
		VerifyCosignImage(ctx, "registry.example/test/image:v1", "key"),
	} {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.Contains(err.Error(), "untrusted") {
			t.Fatalf("expected a sanitized verification failure: %v", err)
		}
	}
	if !strings.Contains(blob.Error(), "failed to verify signature") {
		t.Fatalf("lost the signature refusal diagnostic: %v", blob)
	}
}
