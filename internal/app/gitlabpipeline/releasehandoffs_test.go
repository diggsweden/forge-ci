// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlabpipeline_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	gitlabpipeline "github.com/diggsweden/forge-ci/internal/app/gitlabpipeline"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// handoffRoot is a project directory holding the named hand-offs, each a
// directory, or a link to one when its name ends in "@".
func handoffRoot(t *testing.T, names ...string) string {
	t.Helper()

	root := t.TempDir()

	for _, name := range names {
		if target, linked := strings.CutSuffix(name, "@"); linked {
			require.NoError(t, os.Mkdir(filepath.Join(root, "elsewhere"), 0o700))
			require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, target)))

			continue
		}

		require.NoError(t, os.Mkdir(filepath.Join(root, name), 0o700))
	}

	return root
}

// The release files job gathers exactly the planned build and SBOM jobs'
// hand-offs: a planned job that handed nothing on, or a link in its place,
// and files from a job the plan does not run, are refused before anything
// is gathered. The families are the plan's, not a fixed list.
func TestReleaseFamilies_GatherHandoffsHoldsThemToThePlan(t *testing.T) {
	t.Parallel()

	families := gitlabpipeline.ReleaseFamilies{Version: []string{"java"}, Build: []string{"java"}, SBOM: []string{"rust"}}

	for name, tc := range map[string]struct {
		handoffs []string
		refusal  string
	}{
		"as planned":                  {handoffs: []string{"_release-build-java", "_release-sbom-rust", "_release-bump-java", "_release-build"}},
		"a planned build is gone":     {handoffs: []string{"_release-sbom-rust"}, refusal: `the plan runs "Build: java", which handed nothing on`},
		"a planned build is a link":   {handoffs: []string{"_release-build-java@", "_release-sbom-rust"}, refusal: `the plan runs "Build: java", which handed nothing on`},
		"a planned SBOM is gone":      {handoffs: []string{"_release-build-java"}, refusal: `the plan runs "Build: rust SBOM", which handed nothing on`},
		"an unplanned family's files": {handoffs: []string{"_release-build-java", "_release-sbom-rust", "_release-build-node"}, refusal: `"Build: node" handed files on, but the plan does not run it`},
		"an unplanned SBOM's files":   {handoffs: []string{"_release-build-java", "_release-sbom-rust", "_release-sbom-go"}, refusal: `"Build: go SBOM" handed files on, but the plan does not run it`},
		"a family no list knows":      {handoffs: []string{"_release-build-java", "_release-sbom-rust", "_release-build-zig"}, refusal: `"Build: zig" handed files on`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := handoffRoot(t, tc.handoffs...)

			trees, err := families.GatherHandoffs(root)
			if tc.refusal != "" {
				require.ErrorIs(t, err, errs.ErrValidation)
				require.ErrorContains(t, err, tc.refusal)

				return
			}

			require.NoError(t, err)
			require.Equal(t, []gitlabpipeline.ReleaseHandoff{
				{Tree: "dist", Path: filepath.Join(root, "_release-build-java", "dist")},
				{Tree: "image-context", Path: filepath.Join(root, "_release-build-java", "image-context")},
				{Tree: "dist", Path: filepath.Join(root, "_release-sbom-rust", "dist")},
			}, trees)
		})
	}

	trees, err := gitlabpipeline.ReleaseFamilies{}.GatherHandoffs(handoffRoot(t))
	require.NoError(t, err)
	require.Empty(t, trees, "a release without a family gathers nothing")
}

// The release commit takes the patches of the planned version jobs that
// handed one on, in the plan's order, and refuses one of another family, or
// a link or a file in a hand-off's place.
func TestReleaseFamilies_VersionHandoffsAreThePlans(t *testing.T) {
	t.Parallel()

	families := gitlabpipeline.ReleaseFamilies{Version: []string{"java", "node", "rust"}}

	root := handoffRoot(t, "_release-bump-rust", "_release-bump-java", "_release-build-go")
	dirs, err := families.VersionHandoffs(root)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "_release-bump-java"), filepath.Join(root, "_release-bump-rust")}, dirs)

	_, err = families.VersionHandoffs(handoffRoot(t, "_release-bump-node@"))
	require.ErrorIs(t, err, errs.ErrValidation)
	require.ErrorContains(t, err, "not a directory of its own", "a link is refused, as GatherHandoffs refuses one")

	file := handoffRoot(t)
	require.NoError(t, os.WriteFile(filepath.Join(file, "_release-bump-java"), nil, 0o600))
	_, err = families.VersionHandoffs(file)
	require.ErrorIs(t, err, errs.ErrValidation)
	require.ErrorContains(t, err, "not a directory of its own")

	_, err = families.VersionHandoffs(handoffRoot(t, "_release-bump-java", "_release-bump-go"))
	require.ErrorIs(t, err, errs.ErrValidation)
	require.ErrorContains(t, err, `"Prepare: version (go)" handed files on, but the plan does not run it`)
}
