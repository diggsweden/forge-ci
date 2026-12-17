// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestForgejoLayer_CargoCache(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			fj, ok := d.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires runner Actions cache")
			}
			layer := publishedLayerFor(t, session, d)
			files, restore := cacheWorkflow(t, layer, pinnedImage(t, "CARGO_IMAGE"))
			// Entries outlive a disposable repository with the same name.
			run := live.RunScenario(workContext(t), t, d, live.Scenario{
				Label: "cargo-cache-" + strings.ToLower(rand.Text()[:10]), FixtureDir: t.TempDir(),
				Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "cargo-cache.yml", BaseBranch: "main", Overlays: files, Timeout: 30 * time.Minute},
			})
			if err := fj.VerifyJobSet(workContext(t), run, layer.RunnerTags, "cold", "warm", "workspace-version",
				"changed", "changed-warm", "unavailable", "outage", "competing", "competing-warm", "corrupt"); err != nil {
				t.Fatal(err)
			}
			checkCacheNextPush(t, fj, layer, run, restore)
		})
	}
}

const cacheWorkflowPath = ".forgejo/workflows/cargo-cache.yml"

func checkCacheNextPush(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, first live.RunResult, restore []byte) {
	t.Helper()
	dir := t.TempDir()
	git := fixtureGit(workContext(t), t, d, dir)
	git("clone", "--branch", "main", first.Repo.CloneURL, ".")
	if git("rev-parse", "HEAD") != first.HeadSHA {
		t.Fatal("cache seed commit changed")
	}
	if err := os.WriteFile(filepath.Join(dir, cacheWorkflowPath), restore, 0o600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-m", "test: restore the first push's Cargo cache", "--", cacheWorkflowPath)
	head := git("rev-parse", "HEAD")
	git("push", "origin", "main")
	run, err := d.WaitForRun(workContext(t), first.Repo, live.Trigger{
		Kind: live.TriggerPush, BaseBranch: "main", Workflow: "cargo-cache.yml", HeadSHA: head,
	})
	if err != nil || !run.Succeeded() || run.ID == first.ID {
		t.Fatalf("cache restore run %s: %s: %v; %s", run.ID, run.Status, err, run.FailureMarkers())
	}
	run.Repo = first.Repo
	t.Logf("cross-push restore %s commit=%s", run.WebURL, head)
	if err := d.VerifyJobSet(workContext(t), run, layer.RunnerTags, "warm"); err != nil {
		t.Fatal(err)
	}
}

type crate struct{ name, version, sum string }

func cacheFixture(files map[string]string, dir, version string, dependencies []crate) {
	var manifest, lock strings.Builder
	fmt.Fprintf(&manifest, "[package]\nname='cache-witness'\nversion='%s'\nedition='2021'\n[dependencies]\n", version)
	fmt.Fprintf(&lock, "version = 4\n[[package]]\nname = \"cache-witness\"\nversion = %q\ndependencies = [\n", version)
	for _, dep := range dependencies {
		fmt.Fprintf(&manifest, "%s='=%s'\n", dep.name, dep.version)
		fmt.Fprintf(&lock, " %q,\n", dep.name)
	}
	lock.WriteString("]\n")
	for _, dep := range dependencies {
		fmt.Fprintf(&lock, "[[package]]\nname = %q\nversion = %q\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\nchecksum = %q\n", dep.name, dep.version, dep.sum)
	}
	files[dir+"/Cargo.toml"] = manifest.String()
	files[dir+"/Cargo.lock"] = lock.String()
	files[dir+"/src/lib.rs"] = "// fetch only\n"
}

func cacheWorkflow(t *testing.T, layer live.PublishedLayer, image string) (map[string]string, []byte) {
	t.Helper()
	itoa := crate{"itoa", "1.0.18", "8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682"}
	ryu := crate{"ryu", "1.0.23", "9774ba4a74de5f7b1c1451ed6cd5285a32eddb5cccb8cc655a4e50009e06477f"}
	memchr := crate{"memchr", "2.8.3", "cf8baf1c55e62ffcace7a9f06f4bd9cd3f0c4beb022d3b367256b91b87513d98"}
	files := map[string]string{}
	jobs := map[string]map[string]any{}
	base := layer.WebBaseURL + "/" + layer.OwnerRepo + "/.forgejo/actions/"
	previous := ""
	for _, phase := range []struct {
		name, version, script string
		deps                  []crate
	}{
		{"cold", "0.1.0", cacheCold, []crate{itoa}},
		{"warm", "0.1.0", cacheWarm, []crate{itoa}},
		{"workspace-version", "0.2.0", cacheWarm, []crate{itoa}},
		{"changed", "0.2.0", cacheCold, []crate{itoa, ryu}},
		{"changed-warm", "0.2.0", cacheWarm, []crate{itoa, ryu}},
		{"unavailable", "0.2.0", cacheUnavailable, []crate{itoa}},
		{"outage", "0.2.0", cacheOutage, []crate{itoa}},
		{"competing", "0.2.0", cacheCompeting, []crate{memchr}},
		{"competing-warm", "0.2.0", cacheWarm, []crate{memchr}},
		{"corrupt", "0.2.0", corruptCache(ryu), []crate{ryu}},
	} {
		cacheFixture(files, phase.name, phase.version, phase.deps)
		script := cacheScript(phase.name, phase.script, phase.deps)
		job := map[string]any{"runs-on": layer.RunnerTags, "container": map[string]string{"image": image}, "timeout-minutes": 10, "steps": []map[string]any{
			{"uses": base + "setup-forge-ci@" + layer.SHA, "with": map[string]string{"expected-sha256": layer.EngineDigest}},
			{"uses": base + "checkout-consumer@" + layer.SHA, "with": map[string]string{"object-format": "sha1"}},
			{"shell": "bash", "run": script},
		}}
		if previous != "" {
			job["needs"] = previous
		}
		jobs[phase.name] = job
		previous = phase.name
	}
	body, err := yaml.Marshal(map[string]any{"on": []string{"push"}, "jobs": jobs})
	if err != nil {
		t.Fatal(err)
	}
	files[cacheWorkflowPath] = string(body)
	// On the next push nothing may populate the cache before this job.
	delete(jobs["warm"], "needs")
	restore, err := yaml.Marshal(map[string]any{"on": []string{"push"}, "jobs": map[string]any{"warm": jobs["warm"]}})
	if err != nil {
		t.Fatal(err)
	}

	return files, restore
}

func cacheScript(name, script string, deps []crate) string {
	var beforeFetch string
	switch script {
	case cacheWarm:
		// Check before Cargo has a chance to repair a restore from the network.
		beforeFetch = "touch checking-restore\n" + checkCrates(deps) + "\ntouch restored-before-fetch"
	case cacheCompeting:
		// Both clients must observe a miss before either can finish its locked fetch.
		beforeFetch = `touch "$SIDE.ready"
until [[ -e first.ready && -e second.ready ]]; do
  if (( SECONDS >= 120 )); then touch barrier-timeout; exit 1; fi
  sleep 0.1
done`
	case cacheUnavailable, cacheOutage:
		script += "\ncheck=checksum\n" + checkCrates(deps)
	}

	return "set -euo pipefail\ncd " + name + "\n" + cachePrelude + wrapCargo(beforeFetch) + "check=fetch\n" + script
}

// Assemble markers only at runtime: Forgejo can echo the entire script.
const cachePrelude = `mark() { printf '[CARGO_CACHE:%s]\n' "$1" >&2; }
CARGO_HOME=$(mktemp -d)
export CARGO_HOME
check=endpoint
trap 'if (( $? != 0 )); then mark "failed=$check"; fi; rm -rf "$CARGO_HOME"' EXIT
if [[ -z "${ACTIONS_CACHE_URL:-}" || -z "${ACTIONS_RUNTIME_TOKEN:-}" ]]; then
  exit 1
fi
check=wrapper
fetch() {
  local status=0
  LOCKED_WITNESS="$PWD/$1.locked" forge-ci build cargo fetch --cache > "$1" 2>&1 || status=$?
  # Expose only fixed status strings. Cargo and transport errors may contain credentials.
  for marker in 'cache unavailable;' 'cache restore unavailable or rejected;' 'cache miss;' \
    'cache restored;' 'cache save unavailable;' 'cache uploaded:' 'failed to down'load \
    'cache downloaded (pending verification):' 'save skipped (key already reserved)'; do
    if grep -Fq "$marker" "$1"; then mark "$marker"; fi
  done
  if [[ -f checking-restore && ! -f restored-before-fetch ]]; then mark failed=pre-fetch-checksum; return 1; fi
  if [[ -f barrier-timeout ]]; then mark failed=barrier; return 1; fi
  if [[ -f "$1.unlocked" ]]; then mark failed=unlocked; return 1; fi
  if (( status != 0 )); then mark failed=fetch; return "$status"; fi
  if [[ ! -f "$1.locked" ]]; then mark failed=locked-witness; return 1; fi
}
`
const cacheCold = `fetch result
check=miss
grep -Fq 'Cargo download cache miss;' result
check=upload
grep -Fq 'Cargo download cache uploaded:' result`
const cacheWarm = `fetch result
check=pre-fetch-checksum
test -f restored-before-fetch
check=restore
grep -Fq 'Cargo download cache restored;' result
check=download
grep -Fq 'cache downloaded (pending verification):' result`

func checkCrates(deps []crate) string {
	var checks strings.Builder
	for _, dep := range deps {
		fmt.Fprintf(&checks, "%s  %s-%s.crate\n", dep.sum, dep.name, dep.version)
	}

	return `  (
    cd "$CARGO_HOME/registry/cache/index.crates.io-1949cf8c6b5b557f"
    sha256sum --check --strict <<'SUMS'
` + checks.String() + `SUMS
  )`
}

func wrapCargo(beforeFetch string) string {
	return `export REAL_CARGO="$(command -v cargo)"
mkdir bin
cat > bin/cargo <<'EOF'
#!/bin/bash
set -eu
if [[ "$1" != fetch ]]; then exec "$REAL_CARGO" "$@"; fi
locked=false
for arg in "$@"; do
  if [[ "$arg" == --locked ]]; then locked=true; fi
done
if [[ "$locked" != true ]]; then touch "${LOCKED_WITNESS%.locked}.unlocked"; exit 1; fi
` + beforeFetch + `
"$REAL_CARGO" "$@"
touch "$LOCKED_WITNESS"
EOF
chmod 0500 bin/cargo
export PATH="$PWD/bin:$PATH"
`
}

const cacheUnavailable = `unset ACTIONS_CACHE_URL ACTIONS_RUNTIME_TOKEN
fetch result
check=unavailable-warning
grep -Fq 'warning: Cargo download cache unavailable;' result`
const cacheOutage = `export ACTIONS_CACHE_URL=http://127.0.0.1:1/
fetch result
check=restore-warning
grep -Fq 'warning: Cargo download cache restore unavailable or rejected;' result
check=save-warning
grep -Fq 'cache save unavailable; locked fetch succeeded' result`

// A runner may accept both uploads or return a reservation conflict to one
// client. Each client must have exactly one outcome; the next job checks reuse.
const cacheCompeting = `SIDE=first CARGO_HOME="$CARGO_HOME/first" fetch first.log &
first=$!
SIDE=second CARGO_HOME="$CARGO_HOME/second" fetch second.log &
second=$!
failed=false
wait "$first" || { mark first-failed; failed=true; }
wait "$second" || { mark second-failed; failed=true; }
check=competing-outcomes
uploads=0
conflicts=0
for log in first.log second.log; do
  if ! grep -Fq 'Cargo download cache miss;' "$log"; then mark missing-miss; failed=true; fi
  saved=$(grep -F -o 'Cargo download cache uploaded:' "$log" | wc -l) || [[ $? == 1 ]]
  skipped=$(grep -F -o 'Cargo download cache save skipped (key already reserved):' "$log" | wc -l) || [[ $? == 1 ]]
  if (( saved + skipped == 0 )); then mark missing-outcome; failed=true; fi
  if (( saved > 1 || skipped > 1 )); then mark duplicate-outcome; failed=true; fi
  if (( saved > 0 )) && grep -Fq 'save skipped (key already reserved)' "$log"; then
    mark mixed-outcome; failed=true
  fi
  uploads=$((uploads + saved))
  conflicts=$((conflicts + skipped))
done
if (( uploads > 2 )); then mark uploads=many; else mark "uploads=$uploads"; fi
if (( conflicts > 2 )); then mark conflicts=many; else mark "conflicts=$conflicts"; fi
[[ "$failed" == false ]]
check=reservation-counts
(( uploads >= 1 && uploads + conflicts == 2 ))`

// Seed one invalid crate through the runner's v1 cache API. Only a download
// followed by rejection and a successful locked fetch counts as recovery.
func corruptCache(dep crate) string {
	file := dep.name + "-" + dep.version + ".crate"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(file+" "+dep.sum+"\n")))

	return "file=" + file + "\ncrate_set_sha256=" + digest + "\n" + `check=archive
dir=index.crates.io-1949cf8c6b5b557f
key="forge-ci-cargo-crates-v2-$crate_set_sha256"
mkdir "$dir"
echo invalid > "$dir/$file"
tar -cf bad.tar "$dir/$file"
size=$(wc -c < bad.tar)
cache="${ACTIONS_CACHE_URL%/}/_apis/artifactcache/caches"
send() {
  printf 'header = "Authorization: Bearer %s"\n' "${ACTIONS_RUNTIME_TOKEN:?}" |
    curl -fs --max-time 30 --config - -H 'Accept: application/json;api-version=6.0-preview.1' "$@"
}
check=reserve
response=$(send -H 'Content-Type: application/json' --data "{\"key\":\"$key\",\"version\":\"forge-ci-cargo-crates-tar-v1\",\"cacheSize\":$size}" "$cache")
check=cache-id
[[ "$response" =~ \"cacheId\"[[:space:]]*:[[:space:]]*([1-9][0-9]*) ]]
entry="$cache/${BASH_REMATCH[1]}"
check=patch
send -X PATCH -H 'Content-Type: application/octet-stream' -H "Content-Range: bytes 0-$((size-1))/*" --data-binary @bad.tar "$entry" >/dev/null
check=commit
send -H 'Content-Type: application/json' --data "{\"size\":$size}" "$entry" >/dev/null
check=fetch
fetch result
check=download
grep -Fq 'cache downloaded (pending verification):' result
check=restore-warning
grep -Fq 'cache restore unavailable or rejected;' result
check=unexpected-restore
if grep -Fq 'cache restored;' result; then exit 1; fi
check=checksum
` + "echo '" + dep.sum + `  '"$CARGO_HOME/registry/cache/$dir/$file" | sha256sum --check --strict`
}

func TestOfflineCargoCacheWorkflow(t *testing.T) {
	files, restore := cacheWorkflow(t, live.PublishedLayer{RunnerTags: []string{"linux"}}, "rust:fixture")
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(files[cacheWorkflowPath]), &workflow); err != nil {
		t.Fatal(err)
	}
	if len(workflow.Jobs) != 10 {
		t.Fatal("missing cache phases")
	}
	for phase, job := range workflow.Jobs {
		if got := (live.RunResult{Details: job.Steps[2].Run}).FailureMarkers(); got != (live.RunResult{}).FailureMarkers() {
			t.Fatalf("%s: echoed script produced markers: %s", phase, got)
		}
		cmd := exec.CommandContext(workContext(t), "bash", "-n")
		cmd.Stdin = strings.NewReader(job.Steps[2].Run)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", phase, err, out)
		}
	}
	workflow.Jobs = nil
	if err := yaml.Unmarshal(restore, &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["warm"].Steps
	if len(workflow.Jobs) != 1 || len(steps) != 3 || !strings.Contains(steps[2].Run, cacheWarm) || strings.Contains(string(restore), "needs:") {
		t.Fatal("second push must restore without a seed job")
	}
}

func TestOfflineCargoCacheFallback(t *testing.T) {
	dep := crate{"witness", "1.0.0", fmt.Sprintf("%x", sha256.Sum256([]byte("valid")))}
	const cargo = `#!/bin/bash
set -eu
dir="$CARGO_HOME/registry/cache/index.crates.io-1949cf8c6b5b557f"
mkdir -p "$dir"
if [[ "$CRATE" != missing ]]; then printf '%s' "$CRATE" > "$dir/witness-1.0.0.crate"; fi
`
	// Always report success and the expected diagnostics, even if the wrapper
	// rejects the invocation. Only independent evidence should distinguish cases.
	const engine = `#!/bin/bash
if [[ -z "${ACTIONS_CACHE_URL:-}" ]]; then
  echo 'warning: Cargo download cache unavailable; using locked fetch'
else
  echo 'warning: Cargo download cache restore unavailable or rejected; using locked fetch'
  echo 'warning: Cargo download cache save unavailable; locked fetch succeeded'
fi
case "$MODE" in
  bypass) "$REAL_CARGO" fetch --locked ;;
  unlocked) cargo fetch --verbose ;;
  lookalike) cargo fetch "--target=foo --locked" ;;
  *) cargo fetch --verbose --locked --offline ;;
esac
exit 0
`
	for phase, script := range map[string]string{"unavailable": cacheUnavailable, "outage": cacheOutage} {
		for _, tc := range []struct {
			mode, content string
			pass          bool
		}{
			{"locked", "valid", true},
			{"locked", "missing", false},
			{"locked", "corrupt", false},
			{"unlocked", "valid", false},
			{"lookalike", "valid", false},
			{"bypass", "valid", false},
		} {
			t.Run(phase+"/"+tc.mode+"/"+tc.content, func(t *testing.T) {
				cmd := offlineCacheJob(t, phase, cacheScript(phase, script, []crate{dep}), cargo, engine)
				cmd.Env = append(cmd.Env, "MODE="+tc.mode, "CRATE="+tc.content)
				if out, err := cmd.CombinedOutput(); (err == nil) != tc.pass {
					t.Fatalf("want success=%t, got %v: %s", tc.pass, err, out)
				}
			})
		}
	}
}

func offlineCacheJob(t *testing.T, phase, script, cargo, engine string) *exec.Cmd {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, phase), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"cargo": cargo, "forge-ci": engine} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(workContext(t), "bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "TMPDIR=" + dir,
		"ACTIONS_CACHE_URL=http://cache.invalid/", "ACTIONS_RUNTIME_TOKEN=fixture"}

	return cmd
}

func TestOfflineCargoCacheCompeting(t *testing.T) {
	const engine = `#!/bin/bash
set -eu
outcome=$FIRST
if [[ "$SIDE" == second ]]; then outcome=$SECOND; fi
echo 'private fixture output'
if [[ "$outcome" != hit ]]; then echo 'Cargo download cache miss; running locked fetch'; fi
cargo fetch --locked
upload() { echo 'Cargo download cache uploaded: bytes=1'; }
conflict() { echo 'Cargo download cache save skipped (key already reserved): bytes=0'; }
case "$outcome" in
  upload|hit) upload ;;
  conflict) conflict ;;
  duplicate) upload; upload ;;
  repeated) conflict; conflict ;;
  mixed) upload; conflict ;;
  failure) upload; exit 1 ;;
esac
`
	for _, tc := range []struct {
		first, second      string
		uploads, conflicts int
		failure            string
	}{
		{"upload", "upload", 2, 0, ""},
		{"upload", "conflict", 1, 1, ""},
		{"conflict", "upload", 1, 1, ""},
		{"conflict", "conflict", 0, 2, "failed=reservation-counts"},
		{"upload", "missing", 1, 0, "missing-outcome"},
		{"duplicate", "missing", 2, 0, "duplicate-outcome"},
		{"upload", "repeated", 1, 2, "duplicate-outcome"},
		{"mixed", "missing", 1, 1, "mixed-outcome"},
		{"hit", "upload", 2, 0, "missing-miss"},
		{"failure", "conflict", 1, 1, "first-failed"},
		{"upload", "failure", 2, 0, "second-failed"},
	} {
		t.Run(tc.first+"/"+tc.second, func(t *testing.T) {
			cmd := offlineCacheJob(t, "competing", cacheScript("competing", cacheCompeting, nil), "#!/bin/bash\nexit 0\n", engine)
			cmd.Env = append(cmd.Env, "FIRST="+tc.first, "SECOND="+tc.second)
			out, err := cmd.CombinedOutput()
			if (err == nil) != (tc.failure == "") || strings.Contains(string(out), "private fixture output") {
				t.Fatalf("unexpected competing result: %v: %s", err, out)
			}
			markers := (live.RunResult{Details: "--- job competing (failure) ---\n" + string(out)}).FailureMarkers()
			for _, want := range []string{"--- job competing (failure) ---", fmt.Sprintf("uploads=%d", tc.uploads), fmt.Sprintf("conflicts=%d", tc.conflicts), tc.failure} {
				if !strings.Contains(markers, want) {
					t.Fatalf("missing %q in %s", want, markers)
				}
			}
		})
	}
}

func TestOfflineCargoCacheCorruptDiagnostics(t *testing.T) {
	const fakeCurl = `curl() {
  cat >/dev/null
  echo 'private fixture response'
  if [[ "$FAIL" == "$check" ]]; then return 1; fi
  if [[ "$FAIL" != cache-id ]]; then echo '{"cacheId":1}'; fi
}
`
	script := fakeCurl + cacheScript("corrupt", corruptCache(crate{"witness", "1.0.0", "unused"}), nil)
	for _, step := range []string{"reserve", "cache-id", "patch", "commit"} {
		t.Run(step, func(t *testing.T) {
			cmd := offlineCacheJob(t, "corrupt", script, "#!/bin/bash\nexit 1\n", "#!/bin/bash\nexit 1\n")
			cmd.Env = append(cmd.Env, "FAIL="+step)
			out, err := cmd.CombinedOutput()
			markers := (live.RunResult{Details: "--- job corrupt (failure) ---\n" + string(out)}).FailureMarkers()
			want := "known trace markers: --- job corrupt (failure) ---, [CARGO_CACHE:failed=" + step + "]"
			if err == nil || markers != want || strings.Contains(string(out), "private fixture response") {
				t.Fatalf("unexpected %s diagnostic: %v: %s", step, err, markers)
			}
		})
	}
}
