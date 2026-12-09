// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package releasesetup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/app/releasesetup"
	domain "github.com/diggsweden/forge-ci/internal/domain/consumer"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

func copyForkExamples(t *testing.T, dst string) {
	t.Helper()

	srcRoot := reporoot.Path(t)
	for _, rel := range []string{
		domain.ForkTemplateSignerImage,
		domain.ForkTemplateSelfRelease,
		domain.ForkTemplateSelfRuntime,
		domain.ForkTemplateKanikoJob,
	} {
		data, err := os.ReadFile(filepath.Join(srcRoot, filepath.FromSlash(rel)))
		require.NoError(t, err)

		target := filepath.Join(dst, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
		require.NoError(t, os.WriteFile(target, data, 0o600))
	}
}

func TestSetupFork_ForgejoDryRunAndWriteAgainstRealExamples(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	copyForkExamples(t, dir)

	commit := strings.Repeat("c", 40)
	in := releasesetup.ForkSetupInput{
		Root: dir,
		Fork: domain.ForkInput{
			Forge:                 "forgejo",
			Host:                  "codefloe.com",
			Owner:                 "itiquette",
			Commit:                commit,
			SignerImageRepository: "ghcr.io/itiquette/forge-ci-signer",
			KanikoImageRepository: "ghcr.io/itiquette/forge-ci-kaniko-job",
		},
		DryRun: true,
	}

	res, err := releasesetup.SetupFork(in)
	require.NoError(t, err)
	require.Len(t, res.Written, 5)
	require.Contains(t, res.Placeholders, ".forgejo/workflows/self-runtime-images.yml: PIN_GO_BUILD_DIGEST")
	require.NoFileExists(t, filepath.Join(dir, domain.DefaultsFile))

	in.DryRun = false

	res, err = releasesetup.SetupFork(in)
	require.NoError(t, err)
	require.Len(t, res.Written, 5)
	require.FileExists(t, filepath.Join(dir, domain.DefaultsFile))
	require.FileExists(t, filepath.Join(dir, ".forgejo/workflows/self-signer-image.yml"))
	require.FileExists(t, filepath.Join(dir, ".forgejo/workflows/self-kaniko-job-image.yml"))

	// Second run without --force refuses to overwrite.
	_, err = releasesetup.SetupFork(in)
	require.ErrorIs(t, err, errs.ErrValidation)

	// With --force it refreshes cleanly.
	in.Force = true

	_, err = releasesetup.SetupFork(in)
	require.NoError(t, err)
}

func TestSetupFork_GitLabWritesConsumerDefaults(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	res, err := releasesetup.SetupFork(releasesetup.ForkSetupInput{
		Root: dir,
		Fork: domain.ForkInput{
			Forge: "gitlab",
			Host:  "gitlab.example.org",
			Owner: "team/ci",
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{domain.DefaultsFile}, res.Written)
	require.FileExists(t, filepath.Join(dir, domain.DefaultsFile))
}
