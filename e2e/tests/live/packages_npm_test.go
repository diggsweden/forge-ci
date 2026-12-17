// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestPackages_NPMRegistry(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			layer := publishedLayerFor(t, session, d)
			image := pinnedImage(t, "NPM_IMAGE")
			files := map[string]string{}
			check := func(ctx context.Context, t *testing.T, repo live.Repo, want bool) {
				t.Helper()
				reader, ok := d.(interface {
					HasNPM(ctx context.Context, repo live.Repo) (bool, error)
				})
				if !ok {
					t.Fatal("no npm registry reader")
				}
				if found, err := reader.HasNPM(ctx, repo); err != nil || found != want {
					t.Fatalf("npm presence=%v expected %v: %v", found, want, err)
				}
			}
			run := live.RunScenario(workContext(t), t, d, live.Scenario{
				Label: "npm-registry", FixtureDir: t.TempDir(),
				BeforePush: func(ctx context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
					t.Helper()
					check(ctx, t, *repo, false)
					if fj, ok := d.(*live.ForgejoDriver); ok {
						cleanupPackage(t, *repo, fj.NPMPackage(*repo))
						provisionPackage(ctx, t, fj, *repo, "npm-package")
					}
					path, workflow := npmWorkflow(d.Name(), layer, *repo, image)
					files[path] = workflow
				},
				Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "npm.yml", BaseBranch: "main", Overlays: files},
			})
			check(workContext(t), t, run.Repo, true)
		})
	}
}

func provisionPackage(ctx context.Context, t *testing.T, fj *live.ForgejoDriver, repo live.Repo, kind string) {
	t.Helper()
	path, set := os.LookupEnv("FORGE_CI_E2E_PACKAGE_PUBLISHER")
	if !set {
		provisionRelease(ctx, t, fj, repo, kind)

		return
	}
	if _, err := fj.ConfigurePackagePublisher(ctx, repo, path, "RC_PACKAGE_TOKEN"); err != nil {
		t.Fatal(err)
	}
}

func cleanupPackage(t *testing.T, repo live.Repo, pkg live.OwnerPackage) {
	t.Helper()
	repo.CleanupPackages(t, pkg.Coordinate(), pkg.Remove)
	suite.mu.Lock()
	defer suite.mu.Unlock()
	suite.packages = append(suite.packages, pkg)
}

func npmWorkflow(forge string, layer live.PublishedLayer, repo live.Repo, image string) (string, string) {
	tags := labelsJSON(layer.RunnerTags)
	name := live.NPMName(forge, repo)
	if forge == "forgejo" {
		return ".forgejo/workflows/npm.yml", fmt.Sprintf(`name: npm round trip
on: [push]
jobs:
  package:
    runs-on: %s
    container:
      image: %s
    steps:
      - uses: %s/%s/.forgejo/actions/setup-forge-ci@%s
      - shell: bash
        env:
          FORGEJO_TOKEN: ${{ secrets.RC_PACKAGE_TOKEN }}
          ENGINE: forge-ci
          PACKAGE_NAME: %s
          DIST_TAG_TEMPLATE: 'release.{version}'
          DIST_TAG: release.0.1.0
          REGISTRY: %s/api/packages/%s/npm/
        run: |
          export NODE_AUTH_TOKEN="${FORGEJO_TOKEN:?}"
          %s
`, tags, image, layer.WebBaseURL, layer.OwnerRepo, layer.SHA, fmt.Sprintf("%q", name), layer.WebBaseURL, repo.Owner, strings.ReplaceAll(npmScript, "\n", "\n          "))
	}

	script := gitlabEngine(layer) + `export NODE_AUTH_TOKEN="${CI_JOB_TOKEN:?}" NODE_EXTRA_CA_CERTS="$SSL_CERT_FILE"
export REGISTRY="${CI_API_V4_URL:?}/projects/${CI_PROJECT_ID:?}/packages/npm/"
` + npmScript

	return ".gitlab-ci.yml", fmt.Sprintf(`package:
  image: %s
  tags: %s
  variables:
    PACKAGE_NAME: %s
    DIST_TAG_TEMPLATE: 'release-{version}'
    DIST_TAG: release-0.1.0
  script:
    - |
      %s
`, image, tags, name, strings.ReplaceAll(script, "\n", "\n      "))
}

const npmScript = `set -euo pipefail
consumer=$(mktemp -d)
trap 'rm -rf "$consumer"' EXIT
export HOME="$consumer/home"
mkdir "$HOME"
mkdir pkg
printf '{"name":"%s","version":"0.1.0","main":"index.js"}\n' "$PACKAGE_NAME" > pkg/package.json
echo 'module.exports = 42' > pkg/index.js
(cd pkg && npm pack --silent)
cp pkg/*.tgz "$consumer/original.tgz"
echo NPM_PACK_OK
publish() { "$ENGINE" publish forge-packages deploy --project-type npm --working-dir pkg --npm-tag "$DIST_TAG_TEMPLATE"; }
publish
echo NPM_PUBLISH_OK
"$ENGINE" publish npm write-npmrc --npm-registry "$REGISTRY" --output "$consumer/.npmrc"
cd "$consumer"
export npm_config_userconfig="$consumer/.npmrc" npm_config_cache="$consumer/cache"
printf '{"name":"reader","version":"1.0.0","private":true}\n' > package.json
for attempt in {1..30}; do
  if npm view "$PACKAGE_NAME@0.1.0" dist-tags --json --registry "$REGISTRY" --fetch-retries=0 > tags.json 2> lookup.err; then break; fi
  grep -q 'E404' lookup.err && test "$attempt" -lt 30 || exit 1
  sleep 2
done
node -e 'require("node:assert/strict").equal(require("./tags.json")[process.env.DIST_TAG],"0.1.0")'
echo NPM_TAG_OK
npm view "$PACKAGE_NAME@0.1.0" version --json --registry "$REGISTRY" > version.json
node -e 'require("node:assert/strict").equal(require("./version.json"),"0.1.0")'
install_fresh() {
  npm install "$PACKAGE_NAME@0.1.0" --registry "$REGISTRY" --ignore-scripts --no-audit --no-fund --save-exact --package-lock=true
  node - "$consumer/original.tgz" <<'VERIFY'
` + npmVerifyInstall + `
VERIFY
}
install_fresh
echo NPM_INSTALL_OK
(
  mkdir anonymous
  cd anonymous
  cp ../package.json .
  unset NODE_AUTH_TOKEN NPM_TOKEN FORGEJO_TOKEN CI_JOB_TOKEN GITHUB_TOKEN RELEASE_TOKEN
  export HOME="$PWD" npm_config_userconfig="$PWD/.npmrc" npm_config_cache="$PWD/cache"
  : > .npmrc
  install_fresh
)
echo NPM_ANONYMOUS_OK
cd - >/dev/null
publish > retry.log 2>&1
grep -Fq "$PACKAGE_NAME@0.1.0 is already published with tag $DIST_TAG and this content" retry.log
echo NPM_RETRY_OK
echo 'module.exports = 99' > pkg/index.js
rm pkg/*.tgz
(cd pkg && npm pack --silent)
if publish > conflict.log 2>&1; then echo NPM_OVERWRITE_ACCEPTED; exit 1; fi
grep -Fq "the registry already holds $PACKAGE_NAME@0.1.0 with other content than this release's tarball" conflict.log
echo NPM_CONFLICT_OK
cd "$consumer"
rm -rf node_modules cache package-lock.json
install_fresh`

const npmVerifyInstall = `const assert = require("node:assert/strict")
const { PACKAGE_NAME: name, REGISTRY: registry } = process.env
const path = "node_modules/" + name
const pkg = require("./" + path + "/package.json")
assert.equal(pkg.name, name)
assert.equal(pkg.version, "0.1.0")
const entry = require("./package-lock.json").packages[path]
assert.ok(new URL(entry.resolved).href.startsWith(registry), "unexpected tarball registry")
const algorithm = entry.integrity.split("-")[0]
assert.ok(["sha1", "sha512"].includes(algorithm))
const original = require("node:fs").readFileSync(process.argv[2])
const digest = require("node:crypto").createHash(algorithm).update(original).digest("base64")
assert.equal(entry.integrity, algorithm + "-" + digest, "different tarball")
assert.equal(require(name), 42)`

func TestOfflineNPMInstallIdentity(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires node")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("original.tgz", "original")
	write("node_modules/pkg/package.json", `{"name":"pkg","version":"0.1.0"}`)
	write("node_modules/pkg/index.js", "module.exports = 42")
	const registry = "https://lab.invalid/projects/42/packages/npm/"
	for _, tc := range []struct{ origin, content, want string }{
		{registry, "original", ""},
		{registry, "replacement", "different tarball"},
		{"https://lab.invalid/projects/43/packages/npm/", "original", "unexpected tarball registry"},
	} {
		sum := sha512.Sum512([]byte(tc.content))
		write("package-lock.json", fmt.Sprintf(`{"packages":{"node_modules/pkg":{"resolved":"%spkg.tgz","integrity":"sha512-%s"}}}`,
			tc.origin, base64.StdEncoding.EncodeToString(sum[:])))
		cmd := exec.CommandContext(workContext(t), "node", "-", "original.tgz")
		cmd.Dir, cmd.Env = dir, []string{"PACKAGE_NAME=pkg", "REGISTRY=" + registry}
		cmd.Stdin = strings.NewReader(npmVerifyInstall)
		if out, err := cmd.CombinedOutput(); (err == nil) != (tc.want == "") || !strings.Contains(string(out), tc.want) {
			t.Fatalf("expected %q: %v: %s", tc.want, err, out)
		}
	}
}

func TestOfflineNPMWorkflow(t *testing.T) {
	for _, forge := range []string{"forgejo", "gitlab"} {
		_, body := npmWorkflow(forge, live.PublishedLayer{WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/layer", SHA: strings.Repeat("a", 40), RunnerTags: []string{"linux"}}, live.Repo{ID: 42, Owner: "lab"}, "node:fixture")
		var workflow map[string]any
		if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body, "fci-module-42") || strings.Contains(body, "%!") {
			t.Fatal("invalid rendered package workflow")
		}
	}
	cmd := exec.CommandContext(workContext(t), "bash", "-n")
	cmd.Stdin = strings.NewReader(npmScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
