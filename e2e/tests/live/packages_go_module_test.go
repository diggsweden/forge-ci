// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestPackages_GoModuleFreshConsumer(t *testing.T) {
	runRelease(t, releaseCase{
		label: "pkg-go-module", fixture: "go-cli", kind: "go", forge: "forgejo",
		freshModule: true, verify: consumeGoModule,
	})
}

func goModulePath(t *testing.T, d live.ForgeDriver, repo live.Repo) string {
	t.Helper()
	host := endpointOf(t, d).Host()
	if strings.Contains(host, ":") {
		t.Skip("Go module discovery requires an HTTPS host without a port")
	}
	path := host + "/" + repo.Owner + "/" + repo.Name
	if !regexp.MustCompile(`^[a-z0-9.-]+\.[a-z0-9-]+/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(path) {
		t.Fatalf("invalid Go module path %q", path)
	}

	return path
}

func prepareGoModule(t *testing.T, d live.ForgeDriver, repo live.Repo, files map[string]string) {
	t.Helper()
	files["go.mod"] = "module " + goModulePath(t, d, repo) + "\n\ngo 1.24\n"
	files["greeting/greeting.go"] = "package greeting\nfunc Message() string { return \"fresh module " + repo.Name + "\" }\n"
}

func consumeGoModule(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, _ string) {
	t.Helper()
	repo := run.Repo
	fj, ok := d.(*live.ForgejoDriver)
	if !ok {
		t.Fatal("requires Forgejo")
	}
	commit, err := fj.TagCommit(ctx, repo, releaseTag)
	if err != nil {
		t.Fatal(err)
	}
	if commit != run.Release.Commit {
		t.Fatalf("Forgejo tag %s points to %s, want signed release commit %s", releaseTag, commit, run.Release.Commit)
	}
	pool, ok := endpointOf(t, d).Runners.Ordinary(labcontract.LinuxAMD64)
	if !ok {
		t.Fatal("missing module consumer runner")
	}
	body := fmt.Sprintf(moduleWorkflow, labelsJSON(pool.Tags), goJobImage(t), goModulePath(t, d, repo), releaseTag, run.Release.Commit, repo.Name)
	live.RunScenario(ctx, t, d, live.Scenario{Label: "module-reader", FixtureDir: t.TempDir(), Trigger: live.Trigger{
		Kind: live.TriggerPush, Workflow: "module.yml", BaseBranch: "main", Overlays: map[string]string{".forgejo/workflows/module.yml": body},
	}})
}

const moduleWorkflow = `name: Go module consumer
on: [push]
jobs:
  consume:
    runs-on: %[1]s
    container:
      image: %[2]s
    steps:
      - shell: bash
        run: |
          set -euo pipefail
          export GOPROXY=direct GOSUMDB=off GOTOOLCHAIN=local GIT_TERMINAL_PROMPT=0
          export GOMODCACHE="$PWD/modcache" GOCACHE="$PWD/gocache"
          test ! -e "$GOMODCACHE"
          mkdir consumer
          cd consumer
          go mod init example.invalid/consumer
          go mod download -json '%[3]s@%[4]s' > receipt.json
          jq -e --arg tag 'refs/tags/%[4]s' --arg commit '%[5]s' \
            '.Origin.Ref == $tag and .Origin.Hash == $commit' receipt.json
          go get '%[3]s/greeting@%[4]s'
          test "$(go list -m -f '{{.Version}}' '%[3]s')" = '%[4]s'
          cat > main.go <<'EOF'
          package main
          import ("fmt"; "%[3]s/greeting")
          func main() { fmt.Print(greeting.Message()) }
          EOF
          test "$(go run .)" = 'fresh module %[6]s'
`
