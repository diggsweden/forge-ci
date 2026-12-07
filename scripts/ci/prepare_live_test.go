// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
	"github.com/diggsweden/forge-ci/internal/testutil/testfs"
)

// These tests drive the justfile's image archive recipes offline. A fake go records the preflight's argv and
// refuses; a fake just records each call's argv. The prepare itself,
// `preflight prepare`, is tested in test/live/internal/livetest.

const fakePrepareGo = `#!/usr/bin/env bash
printf '%s\n' "$*" >>"$FAKE_GO_ARGV"
exit 2
`

const fakePrepareJust = `#!/usr/bin/env bash
printf '%s\n' "$*" >>"$FAKE_JUST_ARGV"
`

// prepareLane is one prepared directory and the fakes to run the script on
// it.
type prepareLane struct {
	dir, workDir, argvFile, goArgvFile, envFile string
	env                                         []string
}

func newPrepareLane(t *testing.T) prepareLane {
	t.Helper()

	fakeDir, state := testfs.NewReal(t).Root, testfs.NewReal(t).Root
	writeExecutable(t, filepath.Join(fakeDir, "go"), fakePrepareGo)
	writeExecutable(t, filepath.Join(fakeDir, "just"), fakePrepareJust)

	lane := prepareLane{
		dir:        filepath.Join(state, "prepared"),
		workDir:    testfs.NewReal(t).Root,
		argvFile:   filepath.Join(state, "just-argv"),
		goArgvFile: filepath.Join(state, "go-argv"),
		envFile:    filepath.Join(state, "just-env"),
	}
	if err := os.MkdirAll(lane.dir, 0o700); err != nil {
		t.Fatal(err)
	}

	lane.env = []string{
		"PATH=" + fakeDir + string(os.PathListSeparator) +
			testenv.GNUPath(t, "bash", "sed", "tail", "tee", "date", "mktemp", "rm", "dirname", "wc", "cat") +
			string(os.PathListSeparator) + testenv.ToolPath(t, "git"),
		"HOME=" + testfs.NewReal(t).Root,
		"TMPDIR=" + testfs.NewReal(t).Root,
		"LC_ALL=C",
		"FAKE_GO_ARGV=" + lane.goArgvFile,
		"FAKE_JUST_ARGV=" + lane.argvFile,
		"FAKE_JUST_ENV=" + lane.envFile,
	}

	return lane
}

func readLines(t *testing.T, path string) []string {
	t.Helper()

	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
}

func TestImageArchiveRequiredResources_RefuseBeforeEffects(t *testing.T) {
	just, err := exec.LookPath("just")
	if err != nil {
		t.Skip("requires Just")
	}

	root := reporoot.Path(t)
	for _, recipe := range []string{"buildah-job-image-archive", "kaniko-job-image-archive", "runtime-image-archive"} {
		t.Run(recipe, func(t *testing.T) {
			lane := newPrepareLane(t)

			sentinel := filepath.Join(lane.dir, "archive.tar")
			if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}

			fake := filepath.Join(t.TempDir(), "go with spaces")
			writeExecutable(t, fake, "#!/usr/bin/env bash\nprintf '%s\\0' \"$@\" >\"$FAKE_GO_ARGV\"\nexit 2\n")

			args := []string{"--justfile", filepath.Join(root, "justfile"), recipe}
			if recipe == "runtime-image-archive" {
				args = append(args, "node")
			}

			args = append(args, lane.dir, "required", "2", "4096", "2")
			command := exec.CommandContext(t.Context(), just, args...)

			command.Env = append(slices.Clone(lane.env), "GO="+fake)

			output, err := command.CombinedOutput()
			if err == nil {
				t.Fatalf("unexpected admission: %s", output)
			}

			body, err := os.ReadFile(sentinel)
			if err != nil || string(body) != "keep" {
				t.Fatal("archive changed before admission")
			}

			argv, err := os.ReadFile(lane.goArgvFile)
			if err != nil || !strings.HasSuffix(string(argv), "image-build-settings\x00required\x002\x004096\x002\x00") {
				t.Fatalf("resource argv %q: %v\n%s", argv, err, output)
			}
		})
	}
}

func TestCI_ImagePreparationInheritedRequiredOnly(t *testing.T) {
	just, err := exec.LookPath("just")
	if err != nil {
		t.Skip("requires Just")
	}

	for _, route := range []string{"test-live-image", "buildah-job-image-archive", "kaniko-job-image-archive", "runtime-image-archive"} {
		t.Run(route, func(t *testing.T) {
			lane := newPrepareLane(t)
			fake := filepath.Join(t.TempDir(), "go")
			writeExecutable(t, fake, "#!/usr/bin/env bash\nprintf '%s\\0' \"$@\" >\"$FAKE_GO_ARGV\"\nprintf '%s' \"${FORGE_CI_IMAGE_BUILD_BUDGET-unset}\" >\"$FAKE_JUST_ENV\"\n[[ ${FORGE_CI_IMAGE_BUILD_BUDGET-} != required ]] || exit 2\nexit 0\n")

			lab := filepath.Join(t.TempDir(), "lab with spaces")
			if err := os.Mkdir(lab, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(filepath.Join(lab, "justfile"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			sentinel := filepath.Join(lane.dir, "prepared.env")
			if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}

			env := append(slices.Clone(lane.env), "GO="+fake, "FORGE_CI_IMAGE_BUILD_BUDGET=required")

			args := []string{"--justfile", filepath.Join(reporoot.Path(t), "justfile"), route}
			switch route {
			case "test-live-image":
				args = append(args, "signer", lab)
			case "runtime-image-archive":
				args = append(args, "node", lane.dir)
			default:
				args = append(args, lane.dir)
			}

			cmd := exec.CommandContext(t.Context(), just, args...)

			cmd.Env = env
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("inherited budget lost: %s", out)
			}

			seen, err := os.ReadFile(lane.envFile)
			if err != nil || string(seen) != "required" {
				t.Fatalf("inherited requirement replaced: %q %v", seen, err)
			}

			argv, err := os.ReadFile(lane.goArgvFile)

			if err != nil || !strings.Contains(string(argv), "image-build-settings\x00\x00\x00\x00\x00") {
				t.Fatalf("wrong gate: %q %v", argv, err)
			}

			body, err := os.ReadFile(sentinel)
			if err != nil || string(body) != "keep" {
				t.Fatal("destination changed")
			}

			if calls := readLines(t, lane.argvFile); len(calls) != 0 {
				t.Fatalf("publisher calls: %q", calls)
			}
		})
	}
}
