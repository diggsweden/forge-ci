// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build_test

import (
	"path/filepath"
	"testing"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/testfs"
)

func xcodeExportFixture(t *testing.T) *testfs.Real {
	t.Helper()
	fsys := testfs.NewReal(t)

	root, err := filepath.EvalSymlinks(fsys.Root)
	if err != nil {
		t.Fatal(err)
	}

	fsys.Root = root
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, fsys.MkdirAll(key))
	}

	return fsys
}

// TestXcodeReleaseBuild_MissingExportOptionsNamesItsVariable covers the
// refusal. The error names the env var the operator has to set, taken from the
// caller rather than hard-coded, so a workflow using its own name gets told
// that name.
func TestXcodeReleaseBuild_MissingExportOptionsNamesItsVariable(t *testing.T) {
	fsys, in := xcodeReleaseFixture(t)
	in.ExportOptionsBase64 = ""

	assertXcodePreflightRefusal(t, fsys, in, errs.ErrMissingInput, "export options not found: set EXPORT_OPTIONS_BASE64")
}
