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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// Every built-in demo becomes one commit of exactly its consumer's files,
// executable bits included, and a clean tree, whatever the operator's git
// configuration ignores: here a global ignore of go.mod and of everything.
func TestDemoCheckout_PreservesConsumer(t *testing.T) {
	t.Parallel()

	root := reporoot.Path(t)
	sources, err := filepath.Glob(filepath.Join(root, demoConsumers, "*", "consumer"))
	require.NoError(t, err)
	require.NotEmpty(t, sources)

	home, config := t.TempDir(), t.TempDir()
	ignore := filepath.Join(home, "ignore")
	require.NoError(t, os.WriteFile(ignore, []byte("go.mod\n*\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\texcludesFile = "+ignore+"\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(config, "git"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "git", "ignore"), []byte("go.mod\n*\n"), 0o600))

	hostile := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + config}

	for _, source := range sources {
		name := filepath.Base(filepath.Dir(source))
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			destination := filepath.Join(t.TempDir(), "consumer")

			var stderr bytes.Buffer
			require.NoError(t, DemoCheckout(t.Context(), hostile, &stderr, root, name, destination), "%s", stderr.String())

			want := checkoutFiles(t, source)
			require.Equal(t, want, checkoutFiles(t, destination))

			// The commit has each file, with its executable bit; a clean
			// tree says the commit's bodies are the files'.
			committed := map[string]bool{}

			for line := range strings.Lines(demoGit(t, destination, "ls-tree", "-r", "HEAD")) {
				fields, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
				committed[path] = strings.HasPrefix(fields, "100755 ")
			}

			executable := map[string]bool{}
			for path, file := range want {
				executable[path] = file.Executable
			}

			require.Equal(t, executable, committed)
			require.Equal(t, "1\n", demoGit(t, destination, "rev-list", "--count", "HEAD"))
			require.Empty(t, demoGit(t, destination, "status", "--porcelain=v1", "--untracked-files=all"))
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

// demoGit is the output of git in dir, run as DemoCheckout runs it.
func demoGit(t *testing.T, dir string, args ...string) string {
	t.Helper()

	command := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	command.Env = demoGitEnv(nil)

	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)

	return string(output)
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
