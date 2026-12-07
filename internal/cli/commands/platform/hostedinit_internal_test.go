// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/urfave/cli/v3"

	hostedworkflow "github.com/diggsweden/forge-ci/examples/hosted-build/github-actions"
)

func TestHostedInit_PreviewsAndBootstrapsWithoutOverwrite(t *testing.T) {
	invoke := func(args ...string) (string, error) {
		var stdout bytes.Buffer

		root := &cli.Command{Name: "test", Writer: &stdout, Commands: []*cli.Command{hostedInitCmd()}}
		err := root.Run(t.Context(), append([]string{"test", "hosted-init"}, args...))

		return stdout.String(), err
	}
	if got, err := invoke(); err != nil || got != hostedworkflow.Smoke() {
		t.Fatalf("preview did not return exact bundled workflow; err=%v", err)
	}

	repo := t.TempDir()
	if _, err := invoke("--repo-root", repo); err == nil {
		t.Fatal("accepted a non-checkout")
	}

	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if _, err := invoke("--repo-root", repo); err != nil {
			t.Fatal(err)
		}
	}

	path := filepath.Join(repo, hostedWorkflowDir, hostedworkflow.File)
	if got, err := os.ReadFile(path); err != nil || string(got) != hostedworkflow.Smoke() {
		t.Fatalf("installed bytes differ; err=%v", err)
	}

	if err := os.WriteFile(path, []byte("operator-owned workflow"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := invoke("--repo-root", repo); err == nil {
		t.Fatal("accepted a conflicting workflow")
	}

	if got, err := os.ReadFile(path); err != nil || string(got) != "operator-owned workflow" {
		t.Fatalf("operator file changed; err=%v", err)
	}
}

func TestHostedInit_RefusesSymlinkedWorkflowDirectory(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(repo, ".github")); err != nil {
		t.Fatal(err)
	}

	if err := installHostedWorkflow(repo); err == nil {
		t.Fatal("accepted a symlinked .github directory")
	}

	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("symlink target changed; entries=%v, err=%v", entries, err)
	}
}
