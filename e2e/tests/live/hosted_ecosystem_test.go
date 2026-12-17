// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

const node26Check = `node -e 'require("node:assert/strict").equal(process.versions.node.split(".")[0], "26")'
`

const frontendTests = `npm ci --offline
NODE_OPTIONS=--test-reporter=tap npm test > frontend.tap || { cat frontend.tap; exit 1; }
cat frontend.tap
for name in greetings routes; do
  grep -Eq "^ok [0-9]+ - $name$" frontend.tap || { echo "missing passing test: $name"; exit 1; }
done`

const frontendGreeting = `exports.greet = (name = '') => 'Hello, ' + (name.trim() || 'world') + '!';`

func publicPRFamilies() []string {
	return []string{"npm", "cargo", "cargo-workspace", "cargo-container", "go", "maven", "maven-reactor",
		"gradle", "gradle-service", "android", "android-library", "ios", "meta", "monorepo"}
}

func TestGitHub_PublicConsumerPR(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		source, err := live.FreezeSelfBuild(workContext(t), os.Getenv("FORGE_CI_TEST_SOURCE"))
		if err != nil {
			t.Fatal(err)
		}
		if source.SHA != requiredEnv(t, "ENGINE_REF") {
			t.Fatal("published engine pin differs from the frozen source")
		}
		d := openGitHubDriver(t)
		for _, family := range publicPRFamilies() {
			t.Run(liveCase(t, family), func(t *testing.T) {
				ctx := workContext(t)
				run := live.RunScenario(ctx, t, d, ecosystemPR(t, family))
				builds := []string{"Build " + family}
				switch family {
				case "ios":
					builds = nil
				case "monorepo":
					builds = []string{"Build backend", "Build frontend"}
				}
				requirePRQuality(t, d, run, builds...)
				// Artifacts are run-scoped. Check for reruns after reading them.
				hostedInventory(t, d, run)
			})
		}
	})
}

func ecosystemPR(t *testing.T, family string) live.Scenario {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"nanolinter.toml": `[detect]
auto = true

[verify]
checks = ["secrets", "sast", "typos", "yaml", "markdown"]

[policy]
block = ["secrets", "typos", "yaml", "markdown"]
`}
	head := map[string]string{}
	var image, build, setup, jobs string
	switch family {
	case "npm":
		image = "NPM_IMAGE"
		dir = fixturePath(t, "monorepo/packages/frontend")
		head["src/greeting.js"] = frontendGreeting
		build = node26Check + frontendTests + `
npm run build
node <<'JS'
const assert = require('node:assert/strict');
const { respond } = require('./.output/server.js');
assert.deepEqual(respond('/'), { status: 200, body: 'Hello, world!' });
assert.deepEqual(respond('/health'), { status: 200, body: 'ok' });
assert.equal(respond('/missing').status, 404);
JS`
	case "cargo":
		image = "CARGO_IMAGE"
		dir = fixturePath(t, "cargo-cli")
		head["src/main.rs"] = `fn greet(name: &str) -> String { format!("Hello, {name}!") }
fn main() { println!("{}", greet(&std::env::args().nth(1).unwrap())); }
#[test]
fn greeting() { assert_eq!(greet("Ada"), "Hello, Ada!"); }
`
		build = `cargo test --locked --offline --bin e2e-cargo-cli -- --format pretty --color never > cli.log || { cat cli.log; exit 1; }
cat cli.log
grep -Fx 'test greeting ... ok' cli.log || { echo 'missing passing test: greeting'; exit 1; }
cargo build --workspace --release --locked --offline
test "$(target/release/e2e-cargo-cli Ada)" = "Hello, Ada!"`
	case "cargo-container":
		image = "CARGO_IMAGE"
		dir = fixturePath(t, family)
		head["src/health.txt"] = "ok\n"
		build = `cargo test --locked --offline --test http -- --format pretty --color never > http.log || { cat http.log; exit 1; }
cat http.log
for name in greets_by_name serves_root_and_health refuses_unknown_paths_and_methods; do
  grep -Fx "test $name ... ok" http.log || { echo "missing passing test: $name"; exit 1; }
done
cargo build --release --locked --offline
test -x target/release/hello-cargo-container`
	case "cargo-workspace":
		image = "CARGO_IMAGE"
		dir = fixturePath(t, "cargo-workspace")
		for _, member := range []string{"keytool", "worker"} {
			head[member+"/tests/cli.rs"] = strings.ReplaceAll(`#[test]
fn executable_reports_its_workspace_version() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_@BIN@"))
        .output()
        .expect("run @BIN@");
    assert!(output.status.success());
    assert_eq!(String::from_utf8(output.stdout).unwrap(),
               format!("@BIN@ {}\n", env!("CARGO_PKG_VERSION")));
}
`, "@BIN@", "hello-"+member)
		}
		build = `for pkg in hello-keytool hello-worker; do
  cargo test --package "$pkg" --locked --offline --test cli -- --format pretty --color never > "$pkg.log" || { cat "$pkg.log"; exit 1; }
  cat "$pkg.log"
  grep -Fx 'test executable_reports_its_workspace_version ... ok' "$pkg.log" || {
    echo "missing passing test: $pkg executable_reports_its_workspace_version"; exit 1
  }
done
cargo build --workspace --release --locked --offline
test "$(target/release/hello-keytool)" = "hello-keytool 0.1.0"
test "$(target/release/hello-worker)" = "hello-worker 0.1.0"`
	case "go":
		dir = fixturePath(t, "go-consumer")
		delete(files, "nanolinter.toml") // The Go fixture requires go-vet and go-format.
		head["greeting.go"] = `package main

const serviceName = "my-service"

func greeting(name string) string {
	if name == "" {
		name = "world"
	}
	return "Hello, " + name + "!"
}
`
		setup = `      - uses: actions/setup-go@4a3601121dd01d1626a1e23e37211e3254c1c06c
        with:
          go-version-file: go.mod
          cache: false
`
		build = `go vet ./...
go test -count=1 -v ./... > results.log || { cat results.log; exit 1; }
cat results.log
root=$(go list .)
awk -v root="$root" '
  /^--- PASS: TestGreeting \(/ { greeting = 1 }
  /^--- PASS: TestRoutes \(/ { routes = 1 }
  /^ok[[:space:]]/ {
    if ($2 == root) passed = greeting && routes
    greeting = routes = 0
  }
  END { if (!passed) exit 1 }
' results.log || { echo "missing passing greeting or route test in $root"; exit 1; }`
	case "meta":
		files["install.sh"] = `#!/bin/sh
set -eu
root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
. "$root/lib/greeting.sh"
greeting
`
		head["lib/greeting.sh"] = `greeting() {
  printf '%s\n' 'Hello from a Git-distributed script library'
}
`
		build = `sh -n install.sh
sh -n lib/greeting.sh
message=$(sh install.sh)
test "$message" = "Hello from a Git-distributed script library"`
	case "maven", "maven-reactor":
		image = "MAVEN_IMAGE"
		dir, build = mavenPR(t, family, files, head)
	case "monorepo":
		dir = fixturePath(t, "monorepo")
		delete(files, "nanolinter.toml") // The fixture owns the tree-wide core policy.
		javaGreetingPR(head, "services/backend/", "org.example.fixture")
		head["packages/frontend/src/greeting.js"] = frontendGreeting
		jobs = consumerBuildJob(t, "backend", "backend", "MAVEN_IMAGE", "", "cd services/backend\n"+mavenVerify)
		jobs += consumerBuildJob(t, "frontend", "frontend", "NPM_IMAGE", "", "cd packages/frontend\n"+node26Check+frontendTests)
	case "android", "android-library":
		image = "ANDROID_IMAGE"
		build = androidPR(t, family, files, head)
	case "ios":
		dir = fixturePath(t, "ios-pr")
		delete(files, "nanolinter.toml") // Core checks only; Swift lint is opt-in on macOS.
		const greeter = "Sources/Greeter.swift"
		source := string(readFixtureBytes(t, filepath.Join(dir, greeter)))
		head[greeter] = strings.Replace(source, `\(trimmed)`, `\(trimmed.isEmpty ? "world" : trimmed)`, 1)
		if head[greeter] == source {
			t.Fatal("missing Swift greeting to change on the PR head")
		}
	case "gradle-service":
		image = "MAVEN_IMAGE"
		dir, build = gradleServicePR(t, files, head)
	case "gradle":
		setup = `      - uses: actions/setup-java@be666c2fcd27ec809703dec50e508c2fdc7f6654
        with:
          distribution: temurin
          java-version: 25
`
		build = gradlePR(t, files, head)
	default:
		t.Fatal("unknown PR fixture")
	}
	if jobs == "" && family != "ios" {
		jobs = consumerBuildJob(t, "build", family, image, setup, build)
	}
	files[".github/workflows/pullrequest.yml"] = strings.NewReplacer(
		"@JOBS@", jobs, "@LINT@", pinnedImage(t, "NANOLINTER_IMAGE"),
	).Replace(transferWorkflow(t, `name: Consumer review
on:
  pull_request:
    branches: [main]
permissions:
  contents: read
jobs:
@JOBS@  review:
    permissions:
      contents: read
      actions: read
    uses: @ENGINE@/.github/workflows/pullrequest-orchestrator.yml@@SHA@
    with:
      runtime-image: @RUNTIME@
      nanolinter-image: @LINT@
`))

	return live.Scenario{
		Label: "gh-" + family, FixtureDir: dir,
		Trigger: live.Trigger{Kind: live.TriggerPR, Workflow: "pullrequest.yml", Branch: hostedDevelopment,
			BaseBranch: "main", Overlays: files, HeadChanges: head, Timeout: time.Duration(consumerBuildMinutes(family)+5) * time.Minute},
	}
}

func consumerBuildMinutes(family string) int {
	if family == "android" || family == "android-library" {
		return 30
	}

	return 20
}

func consumerBuildJob(t *testing.T, id, name, image, setup, build string) string {
	t.Helper()
	var container string
	if image != "" {
		container = `    container:
      image: ` + pinnedImage(t, image) + `
      options: --user 1001:0
`
	}

	return strings.NewReplacer(
		"@ID@", id, "@NAME@", name, "@CONTAINER@", container, "@SETUP@", setup,
		"@MINUTES@", strconv.Itoa(consumerBuildMinutes(name)),
		"@BUILD@", strings.ReplaceAll(build, "\n", "\n          "),
	).Replace(`  @ID@:
    name: Build @NAME@
    runs-on: ubuntu-26.04
    timeout-minutes: @MINUTES@
@CONTAINER@    steps:
      - uses: actions/checkout@df4cb1c069e1874edd31b4311f1884172cec0e10
        with:
          ref: ${{ github.event.pull_request.head.sha }}
          persist-credentials: false
@SETUP@      - name: Test and build the reviewed source
        run: |
          @BUILD@
`)
}

func javaGreetingPR(head map[string]string, module, pkg string) {
	path := strings.ReplaceAll(pkg, ".", "/")
	head[module+"src/main/java/"+path+"/Greeting.java"] = `package ` + pkg + `;

/** Says hello. */
public final class Greeting {
  private Greeting() {}

  /** Returns a greeting for the world. */
  public static String greet() {
    return greet("world");
  }

  /** Returns a greeting for the name given, or for the world when it is blank. */
  public static String greet(String name) {
    String who = name == null || name.isBlank() ? "world" : name.strip();
    return "Hello, " + who + "!";
  }
}
`
	head[module+"src/test/java/"+path+"/GreetingTest.java"] = `package ` + pkg + `;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class GreetingTest {
  @Test
  void greetsTheWorld() {
    assertEquals("Hello, world!", Greeting.greet());
  }

  @Test
  void greetsByName() {
    assertEquals("Hello, Ada!", Greeting.greet(" Ada "));
  }

  @Test
  void greetsTheWorldForABlankName() {
    assertEquals("Hello, world!", Greeting.greet("  "));
  }
}
`
}

type consumerPRStep struct {
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
	Run  string            `yaml:"run"`
}

type consumerPRJob struct {
	Minutes   int               `yaml:"timeout-minutes"`
	Name      string            `yaml:"name"`
	Needs     any               `yaml:"needs"`
	Uses      string            `yaml:"uses"`
	With      map[string]string `yaml:"with"`
	RunsOn    string            `yaml:"runs-on"`
	Container map[string]string `yaml:"container"`
	Steps     []consumerPRStep  `yaml:"steps"`
}

func TestOfflineGitHubPublicConsumerPR(t *testing.T) {
	t.Setenv("FORGE_CI_E2E_LAYER_REPO", "example/engine")
	t.Setenv("FORGE_CI_E2E_ENGINE_REF", strings.Repeat("a", 40))
	for _, key := range []string{"RUNTIME_IMAGE", "NANOLINTER_IMAGE", "NPM_IMAGE", "CARGO_IMAGE", "MAVEN_IMAGE", "ANDROID_IMAGE"} {
		t.Setenv("FORGE_CI_E2E_"+key, "example.invalid/"+strings.ToLower(key)+"@sha256:"+strings.Repeat("b", 64))
	}
	for _, family := range publicPRFamilies() {
		t.Run(family, func(t *testing.T) {
			spec := ecosystemPR(t, family)
			base, head := live.OfflinePRTrees(t, spec)
			spec.FixtureDir = head
			for name, content := range spec.Trigger.Overlays {
				if string(readFixtureBytes(t, filepath.Join(base, name))) != content ||
					string(readFixtureBytes(t, filepath.Join(head, name))) != content {
					t.Fatalf("overlay %s did not survive both pushes unchanged", name)
				}
			}
			for name, content := range spec.Trigger.HeadChanges {
				before, err := os.ReadFile(filepath.Join(base, name))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if string(before) == content || string(readFixtureBytes(t, filepath.Join(head, name))) != content {
					t.Fatalf("expected a reviewed change to %s only on the PR head", name)
				}
			}
			var workflow struct {
				Jobs map[string]consumerPRJob `yaml:"jobs"`
			}
			body := spec.Trigger.Overlays[".github/workflows/pullrequest.yml"]
			if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
				t.Fatal(err)
			}
			review := workflow.Jobs["review"]
			if spec.RepoOpts.Private || review.Uses != "example/engine/.github/workflows/pullrequest-orchestrator.yml@"+strings.Repeat("a", 40) {
				t.Fatal("expected a public consumer of the explicit published engine")
			}
			if review.With["runtime-image"] != pinnedImage(t, "RUNTIME_IMAGE") || review.With["nanolinter-image"] != pinnedImage(t, "NANOLINTER_IMAGE") {
				t.Fatal("expected independent runtime and lint pins")
			}
			if family == "ios" {
				if len(workflow.Jobs) != 1 || review.Needs != nil || len(review.With) != 2 {
					t.Fatal("expected only the pinned iOS quality call, without build jobs or Swift lint overrides")
				}
				checkIOSPR(t, base, head)

				return
			}
			ids := []string{"build"}
			if family == "monorepo" {
				ids = []string{"backend", "frontend"}
			}
			if len(workflow.Jobs) != len(ids)+1 || review.Needs != nil {
				t.Fatal("expected independent builds and one review")
			}
			for _, id := range ids {
				checkConsumerBuild(t, spec, family, id, workflow.Jobs[id])
			}
		})
	}
}

func checkConsumerCheckout(t *testing.T, name string, build consumerPRJob) {
	t.Helper()
	if build.Name != "Build "+name || build.RunsOn != "ubuntu-26.04" || build.Needs != nil {
		t.Fatalf("expected independent hosted job Build %s", name)
	}
	steps := build.Steps
	if len(steps) == 0 || steps[0].Uses != "actions/checkout@df4cb1c069e1874edd31b4311f1884172cec0e10" ||
		steps[0].With["ref"] != "${{ github.event.pull_request.head.sha }}" || steps[0].With["persist-credentials"] != "false" {
		t.Fatal("expected pinned checkout of the reviewed head without persisted credentials")
	}
}

func checkConsumerBuild(t *testing.T, spec live.Scenario, family, id string, build consumerPRJob) {
	t.Helper()
	name, dir := family, spec.FixtureDir
	tool, _, _ := strings.Cut(family, "-")
	switch id {
	case "backend":
		name, tool, dir = id, "maven", filepath.Join(dir, "services/backend")
	case "frontend":
		name, tool = id, "npm"
	}
	checkConsumerCheckout(t, name, build)
	steps := build.Steps
	switch family {
	case "android", "android-library":
		if build.Minutes != 30 || spec.Trigger.Timeout <= 30*time.Minute {
			t.Fatal("expected a full 30-minute Android job plus queue time")
		}
		checkAndroidPR(t, spec, family, build)

		return
	case "gradle-service":
		checkGradleServicePR(t, spec, build)

		return
	case "gradle":
		if build.Container != nil {
			t.Fatal("expected native hosted Gradle build")
		}
		checkGradlePR(t, spec, steps)

		return
	case "go":
		checkGoPR(t, dir, build)

		return
	}
	if len(steps) != 2 || steps[1].Run == "" {
		t.Fatal("missing independent build")
	}
	if family == "meta" {
		if build.Container != nil {
			t.Fatal("expected native hosted script checks")
		}
		tool = "sh"
	} else if build.Container["image"] != pinnedImage(t, strings.ToUpper(tool)+"_IMAGE") {
		t.Fatal("expected pinned build image")
	}
	if tool == "maven" {
		if id == "backend" && !strings.HasPrefix(steps[1].Run, "cd services/backend\n") {
			t.Fatal("expected verification in the backend module")
		}
		checkMavenPR(t, family, dir, steps[1].Run, build.Container["options"])

		return
	}
	script := steps[1].Run
	if tool == "npm" {
		dir, script = localNPMBuild(t, dir, id, script)
	}
	if _, err := exec.LookPath(tool); err != nil {
		t.Skipf("requires %s", tool)
	}
	if out, err := runConsumerBuild(t, dir, script); err != nil {
		t.Fatalf("consumer build: %v: %s", err, out)
	}
	switch family {
	case "npm", "monorepo":
		if family == "npm" {
			readFixtureBytes(t, filepath.Join(dir, ".output/server.js"))
		}
		for _, name := range []string{"greetings", "routes"} {
			t.Run("ignored-"+name, func(t *testing.T) {
				checkConsumerFailure(t, dir, script, "test/server.test.js", "test('"+name+"'", "test.skip('"+name+"'", "missing passing test: "+name)
			})
		}
	case "cargo":
		t.Run("ignored-greeting", func(t *testing.T) {
			checkConsumerFailure(t, dir, script, "src/main.rs", "fn greeting()", "#[ignore]\nfn greeting()", "missing passing test: greeting")
		})
	case "cargo-workspace":
		checkCargoWorkspaceFailures(t, dir, script)
	case "cargo-container":
		t.Run("ignored-route-test", func(t *testing.T) {
			checkConsumerFailure(t, dir, script, "tests/http.rs", "fn serves_root_and_health()", "#[ignore]\nfn serves_root_and_health()", "missing passing test: serves_root_and_health")
		})
		t.Run("wrong-health", func(t *testing.T) {
			checkConsumerFailure(t, dir, script, "src/health.txt", "ok\n", "starting\n", "test serves_root_and_health ... FAILED")
		})
	}
}

func checkConsumerFailure(t *testing.T, dir, script, file, before, after, diagnostic string) {
	t.Helper()
	path := filepath.Join(dir, file)
	original := readFixtureBytes(t, path)
	changed := strings.Replace(string(original), before, after, 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runConsumerBuild(t, dir, script)
	if restore := os.WriteFile(path, original, 0o600); restore != nil {
		t.Fatal(restore)
	}
	if err == nil || !strings.Contains(string(out), diagnostic) {
		t.Fatalf("expected %q: %v: %s", diagnostic, err, out)
	}
}

func checkGoPR(t *testing.T, dir string, build consumerPRJob) {
	t.Helper()
	steps := build.Steps
	if build.Container != nil || len(steps) != 3 || steps[1].Uses != "actions/setup-go@4a3601121dd01d1626a1e23e37211e3254c1c06c" ||
		steps[1].With["go-version-file"] != "go.mod" || steps[1].With["cache"] != "false" ||
		!strings.HasPrefix(steps[2].Run, "go vet ./...\ngo test -count=1 -v ./...") {
		t.Fatal("expected pinned native Go setup, vet and uncached tests")
	}
	checks, policy, ok := strings.Cut(string(readFixtureBytes(t, filepath.Join(dir, "nanolinter.toml"))), "[policy]")
	for _, check := range []string{`"go-vet"`, `"go-format"`} {
		if !ok || !strings.Contains(checks, check) || !strings.Contains(policy, check) {
			t.Fatalf("missing blocking Go check %s", check)
		}
	}
	if out, err := runConsumerBuild(t, dir, steps[2].Run); err != nil {
		t.Fatalf("Go consumer build: %v: %s", err, out)
	}
	t.Run("unrelated-package", func(t *testing.T) {
		other := filepath.Join(dir, "other")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		const decoy = `package other
import "testing"
func TestGreeting(t *testing.T) {}
`
		if err := os.WriteFile(filepath.Join(other, "other_test.go"), []byte(decoy), 0o600); err != nil {
			t.Fatal(err)
		}
		const signature = "func TestGreeting(t *testing.T) {"
		checkConsumerFailure(t, dir, steps[2].Run, "main_test.go", signature, signature+"\n\tt.Skip()",
			"missing passing greeting or route test in example.invalid/go-consumer")
		results := string(readFixtureBytes(t, filepath.Join(dir, "results.log")))
		if !strings.Contains(results, "--- PASS: TestGreeting (") || !strings.Contains(results, "--- SKIP: TestGreeting (") {
			t.Fatalf("expected skipped root test and passing namesake: %s", results)
		}
	})
}

// Check the hosted image contract, but run npm with the local Node version.
func localNPMBuild(t *testing.T, dir, id, script string) (string, string) {
	t.Helper()
	prefix := node26Check
	if id == "frontend" {
		prefix = "cd packages/frontend\n" + prefix
		dir = filepath.Join(dir, "packages/frontend")
	}
	script, ok := strings.CutPrefix(script, prefix)
	if !ok || (id == "frontend" && strings.TrimSpace(script) != frontendTests) ||
		(id == "build" && !strings.HasPrefix(script, frontendTests+"\nnpm run build\n")) {
		t.Fatal("expected hosted Node 26 guard before frontend install and tests")
	}

	return dir, script
}

func runConsumerBuild(t *testing.T, dir, script string) ([]byte, error) {
	t.Helper()
	cmd := exec.CommandContext(workContext(t), "sh", "-e")
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(script)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "npm_config_offline=true",
		"GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOMAXPROCS=" + os.Getenv("GOMAXPROCS")}

	return cmd.CombinedOutput()
}

// A workspace-wide --test cli succeeds when only one member has the target.
func checkCargoWorkspaceFailures(t *testing.T, dir, script string) {
	t.Helper()
	for _, member := range []string{"keytool", "worker"} {
		t.Run("ignored-"+member, func(t *testing.T) {
			const signature = "fn executable_reports_its_workspace_version()"
			checkConsumerFailure(t, dir, script, member+"/tests/cli.rs", signature, "#[ignore]\n"+signature,
				"missing passing test: hello-"+member+" executable_reports_its_workspace_version")
		})
		t.Run("missing-"+member, func(t *testing.T) {
			path := filepath.Join(dir, member, "tests", "cli.rs")
			if err := os.Rename(path, path+".disabled"); err != nil {
				t.Fatal(err)
			}
			out, err := runConsumerBuild(t, dir, script)
			if restore := os.Rename(path+".disabled", path); restore != nil {
				t.Fatal(restore)
			}
			if err == nil || !strings.Contains(string(out), "no test target named `cli`") || !strings.Contains(string(out), "hello-"+member) {
				t.Fatalf("expected Cargo to reject missing %s CLI test: %v: %s", member, err, out)
			}
		})
	}
}
