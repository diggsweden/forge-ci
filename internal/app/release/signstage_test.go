// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
)

type stubStageSigner struct {
	ext    string
	signed []string
}

func (s *stubStageSigner) Extensions() []string { return []string{s.ext} }

func (s *stubStageSigner) SignFile(_ context.Context, file string) error {
	s.signed = append(s.signed, filepath.ToSlash(file))

	return os.WriteFile(file+s.ext, []byte("sig:"+filepath.Base(file)), 0o644)
}

func TestSignStage_GeneratesProvenanceSignsFilesEvidenceAndFinalizesManifest(t *testing.T) {
	t.Chdir(t.TempDir())

	require.NoError(t, os.MkdirAll("dist", 0o755))
	require.NoError(t, os.WriteFile("dist/app.tgz", []byte("app-binary"), 0o644))
	require.NoError(t, os.WriteFile("dist/evidence.json", []byte(`{"ok":true}`), 0o644))

	filesIn := apprelease.FilesInput{
		DistDir:          "dist",
		ManifestFile:     "dist/release-files.json",
		ManifestExplicit: true,
	}

	_, err := apprelease.DeclareReleaseFiles(apprelease.DeclareReleaseFilesInput{
		FilesInput:    filesIn,
		Assets:        []string{"dist/app.tgz"},
		EvidenceFiles: []string{"dist/evidence.json"},
	})
	require.NoError(t, err)

	fileSigner := &stubStageSigner{ext: ".asc"}
	evidenceSigner := &stubStageSigner{ext: ".sigstore.json"}

	var out bytes.Buffer

	manifest, err := apprelease.SignStage(t.Context(), apprelease.SignStageDeps{
		FileSigner:     fileSigner,
		EvidenceSigner: evidenceSigner,
	}, &out, apprelease.SignStageInput{
		ReleaseFiles: filesIn,
		Provenance: apprelease.ProvenanceInput{
			RepositoryURL: "https://gitlab.example/diggsweden/example",
			Ref:           "v1.2.3",
			SHA:           "1111111111111111111111111111111111111111",
			Workflow:      "gitlab/release.yml",
			BuilderID:     "https://gitlab.example/diggsweden/example/.gitlab-ci.yml",
		},
		SignEvidence: true,
	})
	require.NoError(t, err)
	require.NotNil(t, manifest)

	require.FileExists(t, "dist/slsa-provenance.intoto.json")
	require.FileExists(t, "dist/slsa-provenance.intoto.json.asc")
	require.FileExists(t, "dist/checksums.sha256.asc")
	require.FileExists(t, "dist/app.tgz.asc")
	require.FileExists(t, "dist/evidence.json.sigstore.json")

	require.Contains(t, fileSigner.signed, "dist/checksums.sha256")
	require.Contains(t, fileSigner.signed, "dist/app.tgz")
	require.Contains(t, fileSigner.signed, "dist/slsa-provenance.intoto.json")
	require.Equal(t, []string{"dist/evidence.json"}, evidenceSigner.signed)

	// Finalized manifest must pass strict validation.
	require.NoError(t, apprelease.ValidateReleaseFileManifest(apprelease.ValidateReleaseFileManifestInput{
		FilesInput: filesIn,
	}))
}
