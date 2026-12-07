// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// Every built-in demo becomes one commit of exactly its consumer's files,
// executable bits included, and a clean tree.
func TestDemoCheckout_PreservesConsumer(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	sources, err := filepath.Glob(filepath.Join(root, demoConsumers, "*", "consumer"))
	require.NoError(t, err)
	require.NotEmpty(t, sources)

	for _, source := range sources {
		name := filepath.Base(filepath.Dir(source))
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			destination := filepath.Join(t.TempDir(), "consumer")

			var stderr bytes.Buffer
			require.NoError(t, DemoCheckout(t.Context(), nil, &stderr, root, name, destination), "%s", stderr.String())
			require.Equal(t, checkoutFiles(t, source), checkoutFiles(t, destination))

			for _, check := range []struct {
				args []string
				want string
			}{
				{[]string{"rev-list", "--count", "HEAD"}, "1\n"},
				{[]string{"status", "--porcelain=v1", "--untracked-files=all"}, ""},
			} {
				output, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", destination}, check.args...)...).CombinedOutput()
				require.NoError(t, err, "%s", output)
				require.Equal(t, check.want, string(output))
			}
		})
	}
}

// A refused checkout leaves its destination as it was.
func TestDemoCheckout_Refuses(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	occupied := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(occupied, "keep"), []byte("original"), 0o600))

	for _, tc := range []struct {
		name, demo, destination, want string
	}{
		{"not empty", "hello-maven-service", occupied, "exists and is not empty"},
		{"path as name", "../demos", t.TempDir(), "lowercase letters, digits and hyphens"},
		{"no such demo", "hello-nothing", t.TempDir(), `no demo "hello-nothing"`},
		{"no destination", "hello-go-cli", "", "needs a destination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := DemoCheckout(t.Context(), nil, &bytes.Buffer{}, root, tc.demo, tc.destination)
			require.ErrorIs(t, err, errs.ErrValidation)
			require.ErrorContains(t, err, tc.want)
		})
	}

	require.Equal(t, map[string]checkoutFile{"keep": {Body: "original"}}, checkoutFiles(t, occupied))
}

type checkoutFile struct {
	Body       string
	Executable bool
}

// checkoutFiles is each regular file under root, .git left out.
func checkoutFiles(t *testing.T, root string) map[string]checkoutFile {
	t.Helper()

	files := make(map[string]checkoutFile)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}

			return nil
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() {
			return errors.New("nonregular consumer member: " + path)
		}

		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		files[filepath.ToSlash(relative)] = checkoutFile{Body: string(body), Executable: info.Mode()&0o111 != 0}

		return nil
	})
	require.NoError(t, err)

	return files
}
