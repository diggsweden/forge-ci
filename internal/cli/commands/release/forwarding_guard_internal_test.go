// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/testutil/cliroot"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestGPGImportCommand_ForwardsResolvedPassphraseWithoutOutput(t *testing.T) {
	testenv.New(t)
	t.Setenv("GPG_PRIVATE_KEY", "synthetic-private-key")
	t.Setenv("GPG_PASSPHRASE", "env-secret-fixture")

	var got apprelease.GPGImportInput

	calls := 0
	command := gpgImportCommand(func(_ context.Context, _ *cli.Command, in apprelease.GPGImportInput) error {
		calls++
		got = in

		return nil
	})

	var out bytes.Buffer

	command.Writer = &out
	command.ErrWriter = &out

	require.NoError(t, cliroot.Run(t.Context(), command, []string{"import", "--git-user-signingkey", "--git-commit-sign", "--git-config-global"}))
	require.Equal(t, 1, calls)
	require.Equal(t, apprelease.GPGImportInput{PrivateKey: "synthetic-private-key", Passphrase: "env-secret-fixture", GitUserSigningKey: true, GitCommitGPGSign: true, GitConfigGlobal: true}, got)
	require.Empty(t, out.String())
}

func TestPublishCommand_ForwardsEveryAssetInOrder(t *testing.T) {
	for _, manifest := range []bool{false, true} {
		t.Run(map[bool]string{false: "explicit", true: "manifest"}[manifest], func(t *testing.T) {
			testenv.New(t)
			t.Chdir(t.TempDir())
			require.NoError(t, os.Mkdir("dist", 0o700))

			for _, name := range []string{"notes.md", "z.tgz", "z.tgz.sigstore.json", "a.tgz", "a.tgz.sigstore.json", "checksums.sha256", "checksums.sha256.sigstore.json", "slsa-provenance.intoto.json", "slsa-provenance.intoto.json.sigstore.json"} {
				require.NoError(t, os.WriteFile(filepath.Join("dist", name), []byte("fixture"), 0o600))
			}

			log, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			require.NoError(t, err)

			previous := os.Stderr
			os.Stderr = log

			t.Cleanup(func() { os.Stderr = previous; _ = log.Close() })

			args := []string{New().Name, "publish", "--dry-run", "--draft=" + strconv.FormatBool(manifest), "--tag", "v1.2.3", "--repository", "owner/repo", "--release-notes-file", "dist/notes.md"}
			if manifest {
				require.NoError(t, os.WriteFile("dist/release-files.json", []byte(`{"version":1,"assets":[{"name":"z.tgz","path":"dist/z.tgz","source":"fixture"},{"name":"a.tgz","path":"dist/a.tgz","source":"fixture"},{"name":"z.tgz.sigstore.json","path":"dist/z.tgz.sigstore.json","source":"fixture"},{"name":"a.tgz.sigstore.json","path":"dist/a.tgz.sigstore.json","source":"fixture"},{"name":"checksums.sha256","path":"dist/checksums.sha256","source":"fixture"},{"name":"checksums.sha256.sigstore.json","path":"dist/checksums.sha256.sigstore.json","source":"fixture"},{"name":"slsa-provenance.intoto.json","path":"dist/slsa-provenance.intoto.json","source":"fixture"},{"name":"slsa-provenance.intoto.json.sigstore.json","path":"dist/slsa-provenance.intoto.json.sigstore.json","source":"fixture"}],"checksums":[{"name":"checksums.sha256","path":"dist/checksums.sha256","source":"fixture"}],"provenance":[{"name":"slsa-provenance.intoto.json","path":"dist/slsa-provenance.intoto.json","source":"fixture"}]}`), 0o600))
			} else {
				args = append(args, "--asset", "dist/z.tgz", "--asset", "dist/a.tgz", "--asset", "dist/checksums.sha256")
			}

			require.NoError(t, cliroot.Run(t.Context(), New(), args))

			body, err := os.ReadFile(log.Name())
			require.NoError(t, err)
			require.Contains(t, string(body), "draft="+strconv.FormatBool(manifest)+", prerelease=false")

			var assets []string

			for line := range strings.SplitSeq(string(body), "\n") {
				if value, ok := strings.CutPrefix(line, "[dry-run] would upload asset "); ok {
					assets = append(assets, value)
				}
			}

			want := []string{"dist/z.tgz", "dist/a.tgz", "dist/checksums.sha256"}
			if manifest {
				want = []string{"dist/z.tgz", "dist/a.tgz", "dist/z.tgz.sigstore.json", "dist/a.tgz.sigstore.json", "dist/checksums.sha256", "dist/checksums.sha256.sigstore.json", "dist/slsa-provenance.intoto.json", "dist/slsa-provenance.intoto.json.sigstore.json"}
			}

			require.Equal(t, want, assets)
		})
	}
}
