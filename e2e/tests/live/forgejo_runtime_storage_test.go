// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestForgejo_RuntimeStorage(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		fj, ok := driver.(*live.ForgejoDriver)
		if !ok {
			continue
		}
		t.Run(liveCase(t, string(fj.Endpoint().Name)), func(t *testing.T) {
			pool, err := live.ForgejoRuntimeBuilder(fj.Endpoint())
			if err != nil {
				t.Fatal(err)
			}
			if pool.JobProfile != labcontract.JobProfileNestedContainer {
				t.Fatal("storage qualification requires the nested-container pool")
			}
			image := pinnedImage(t, "BUILDAH_IMAGE")
			layer := publishedLayerFor(t, session, fj)
			body := forgejoStorageWorkflow(layer, image, pool.Tags)
			ctx := workContext(t)
			run := live.RunScenario(ctx, t, fj, live.Scenario{
				Label: "runtime-storage", FixtureDir: t.TempDir(),
				Trigger: live.Trigger{
					Kind: live.TriggerPush, Workflow: "storage.yml", BaseBranch: "main", Timeout: pipelineWait(),
					Overlays: map[string]string{".forgejo/workflows/storage.yml": body},
				},
			})
			trace, err := fj.SingleJobLog(ctx, run, "storage", pool.Tags...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(trace, "STORAGE_OK:overlay:"+run.HeadSHA) || !strings.Contains(trace, "RUN_OK:"+run.HeadSHA) {
				t.Fatal("missing nested overlay or RUN confirmation for the pushed commit")
			}
			t.Logf("verified overlay on %v with %s", pool.Tags, image)
			for _, marker := range []string{"FUSE:present", "FUSE:absent", "overlay/fuse-overlayfs unavailable"} {
				if strings.Contains(trace, marker) {
					t.Log(marker)
				}
			}
		})
	}
}

func forgejoStorageWorkflow(layer live.PublishedLayer, image string, labels []string) string {
	return fmt.Sprintf(`on: [push]
jobs:
  storage:
    runs-on: %s
    env:
      FORGE_CI_PROVIDER: forgejo
    container:
      image: %s
    steps:
      - uses: %s/%s/.forgejo/actions/setup-forge-ci@%s
        with:
          expected-sha256: %q
      - id: setup
        shell: bash
        run: |
          set -euo pipefail
          [[ "${CI_TEMP_DIR:?}" != / && -d "$CI_TEMP_DIR" && -w "$CI_TEMP_DIR" ]]
          mountpoint -q -- "$CI_TEMP_DIR"
          fuse=absent
          if [[ -c /dev/fuse ]]; then fuse=present; fi
          echo "FUSE:$fuse"
          fs=$(findmnt -n -o FSTYPE -T "$CI_TEMP_DIR" 2>/dev/null) || fs=unknown
          case "$fs" in
            ext4|xfs|btrfs|overlay|tmpfs|zfs|unknown) ;;
            *) fs=other ;;
          esac
          echo "STORAGE_FS:$fs"
          uid=unexpected
          if [[ $EUID == 1000 ]]; then uid=expected; fi
          echo "STORAGE_UID:$uid"

          # Setup leaves its private directory on failure. Only inspect a unique
          # new store, after the retry has replaced the forced-FUSE config.
          shopt -s nullglob
          before=("$CI_TEMP_DIR"/forge-ci-buildah-*)
          diagnose() {
            local root='' candidate old
            for candidate in "$CI_TEMP_DIR"/forge-ci-buildah-*; do
              for old in "${before[@]}"; do
                if [[ "$candidate" == "$old" ]]; then continue 2; fi
              done
              [[ -z "$root" ]] || return
              root=$candidate
            done
            [[ -d "$root" && ! -L "$root" && -O "$root" ]] || return
            local conf=$root/containers-storage.conf
            [[ -f "$conf" && ! -L "$conf" ]] || return
            local config
            config=$(<"$conf") || return
            [[ "$config" == *'driver = "overlay"'* && "$config" != *mount_program* ]] || return
            local graph=$root/containers-storage/graph
            local flag=$graph/overlay/.has-mount-program
            if [[ ! -L "$root/containers-storage" && ! -L "$graph" && ! -L "$graph/overlay" && -f "$flag" && ! -L "$flag" ]]; then
              case "$(<"$flag")" in
                true) program=true ;;
                false) program=false ;;
              esac
            fi
            # The probe is reset with the graph and written only after info.
            local file=$root/container-storage-probe/Containerfile
            if [[ ! -L "$root/container-storage-probe" && ! -L "$file" && -f "$file" && -s "$file" ]]; then probe=prepared; fi
            # containers/storage caches native overlay detection separately
            # from the helper marker. Never print its path-bearing error.
            local run=$root/containers-storage/run/containers
            local supported=$run/overlay/overlay-true rejected=$run/overlay/overlay-false
            [[ ! -L "$root/containers-storage" && ! -L "$root/containers-storage/run" && ! -L "$run" && ! -L "$run/overlay" ]] || return
            [[ ! -L "$supported" && ! -L "$rejected" ]] || return
            if [[ -f "$supported" && ! -e "$rejected" ]]; then
              native=supported
            elif [[ -f "$rejected" && ! -e "$supported" ]]; then
              case "$(<"$rejected")" in
                *"unable to create kernel-style whiteout"*) native=whiteout ;;
                *"delete an item in the merged directory"*) native=delete ;;
                *"multiple lowers feature"*) native=lowers ;;
                *"not supported over"*) native=mount ;;
                *) native=rejected ;;
              esac
            fi
          }
          forge-ci container setup-image-builder --image-builder buildah \
            --require-layered-storage --probe-build=true --install-packages=false || {
              status=$?
              program=unknown
              probe=unknown
              native=unknown
              diagnose 2>/dev/null || :
              echo "STORAGE_NATIVE:$native"
              echo "STORAGE_MOUNT_PROGRAM:$program"
              echo "STORAGE_PROBE:$probe"
              exit "$status"
          }
      - shell: bash
        env:
          EXPECTED_CONF: ${{ steps.setup.outputs.storage-conf }}
        run: |
          set -euo pipefail
          [[ -f "${CONTAINERS_STORAGE_CONF:?}" && "$CONTAINERS_STORAGE_CONF" == "${EXPECTED_CONF:?}" ]]
          root=${EXPECTED_CONF%%/*}
          [[ -d "${TMPDIR:?}" && "$TMPDIR" == "$root/container-tmp" ]]
          [[ "${XDG_RUNTIME_DIR:?}" == "$root/containers-storage/run" ]]
          [[ "${CI_TEMP_DIR:?}" != / && -w "$CI_TEMP_DIR" && "$root" == "$CI_TEMP_DIR/"* ]]
          mountpoint -q -- "$CI_TEMP_DIR"
          graph=$root/containers-storage/graph
          store=$(buildah info --format '{{.store.GraphDriverName}}:{{.store.GraphRoot}}:{{.store.RunRoot}}')
          [[ "$store" == "overlay:$graph:$XDG_RUNTIME_DIR/containers" ]]
          [[ "$(findmnt -n -o TARGET -T "$graph")" == "$CI_TEMP_DIR" ]]
          echo "STORAGE_OK:${store%%%%:*}:${GITHUB_SHA:?}"
      - shell: bash
        env:
          EXPECTED_CONF: ${{ steps.setup.outputs.storage-conf }}
        run: |
          set -euo pipefail
          [[ "${CONTAINERS_STORAGE_CONF:?}" == "${EXPECTED_CONF:?}" ]]
          work=$(mktemp -d)
          trap 'rm -rf -- "$work"' EXIT
          mkdir "$work/context"
          cp "$(command -v forge-ci)" "$work/context/forge-ci"
          cat >"$work/context/Containerfile" <<'EOF'
          FROM scratch
          COPY forge-ci /forge-ci
          RUN ["/forge-ci", "--version"]
          EOF
          buildah bud --pull=never --no-cache --network=none --iidfile "$work/id" "$work/context"
          buildah rmi "$(cat "$work/id")"
          echo "RUN_OK:${GITHUB_SHA:?}"
`, labelsJSON(labels), image, layer.WebBaseURL, layer.OwnerRepo, layer.SHA, layer.EngineDigest)
}

func TestOfflineForgejoRuntimeStorage(t *testing.T) {
	layer := live.PublishedLayer{WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/layer", SHA: strings.Repeat("a", 40), EngineDigest: strings.Repeat("b", 64)}
	image := "lab.invalid/demo/build@sha256:" + strings.Repeat("c", 64)
	labels := []string{"nested", "native"}
	var workflow struct {
		Jobs map[string]struct {
			Labels    []string `yaml:"runs-on"`
			Container struct {
				Image string `yaml:"image"`
			} `yaml:"container"`
			Steps []struct {
				Uses string            `yaml:"uses"`
				ID   string            `yaml:"id"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(forgejoStorageWorkflow(layer, image, labels)), &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["storage"]
	if len(workflow.Jobs) != 1 || !slices.Equal(job.Labels, labels) || job.Container.Image != image || len(job.Steps) != 4 {
		t.Fatal("expected one four-step job on the pinned runtime builder")
	}
	install, setup, verify := job.Steps[0], job.Steps[1], job.Steps[2]
	if install.Uses != "https://lab.invalid/lab/layer/.forgejo/actions/setup-forge-ci@"+layer.SHA || install.With["expected-sha256"] != layer.EngineDigest {
		t.Fatal("missing scratch layer or engine pin")
	}
	if setup.ID != "setup" || !strings.Contains(setup.Run, "--require-layered-storage --probe-build=true") ||
		verify.Env["EXPECTED_CONF"] != "${{ steps.setup.outputs.storage-conf }}" {
		t.Fatal("missing strict probe or cross-step storage handoff")
	}
	for _, step := range job.Steps[1:] {
		cmd := exec.CommandContext(t.Context(), "bash", "-n")
		cmd.Stdin = strings.NewReader(step.Run)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("invalid storage script: %v: %s", err, out)
		}
	}
	checkStorageSetup(t, setup.Run)
	checkStorageHandoff(t, verify.Run)
}

func checkStorageSetup(t *testing.T, script string) {
	t.Helper()
	if got := (live.RunResult{Details: script}).FailureMarkers(); strings.Contains(got, "STORAGE_") || strings.Contains(got, "FUSE:") {
		t.Fatal("echoed setup script produced storage evidence")
	}
	for _, tc := range []struct {
		mode, flag, program, probe string
		status                     int
	}{
		{"retry", "true", "true", "prepared", 37},
		{"info", "false", "false", "unknown", 37},
		{"retry", "invalid-value", "unknown", "prepared", 37},
		{"linked", "false", "false", "prepared", 37},
		{"dangling", "false", "false", "prepared", 37},
		{"forced", "true", "unknown", "unknown", 37},
		{"stale", "true", "unknown", "unknown", 37},
		{"ambiguous", "false", "unknown", "unknown", 37},
		{"unmounted", "", "", "", 1},
		{"success", "", "", "", 0},
	} {
		cmd := exec.CommandContext(t.Context(), "bash")
		cmd.Env = []string{"CI_TEMP_DIR=" + t.TempDir(), "MODE=" + tc.mode, "FLAG=" + tc.flag}
		cmd.Stdin = strings.NewReader(`mountpoint() { [[ "$3" == "$CI_TEMP_DIR" && "$MODE" != unmounted ]]; }
findmnt() { echo invalid-filesystem; }
forge-ci() {
  echo called
  if [[ $MODE == success ]]; then return 0; fi
  local root=$CI_TEMP_DIR/forge-ci-buildah-123
  local overlay=$root/containers-storage/graph/overlay
  mkdir -p "$overlay" "$root/container-storage-probe"
  if [[ $MODE == ambiguous ]]; then mkdir "$CI_TEMP_DIR/forge-ci-buildah-456"; fi
  echo 'driver = "overlay"' > "$root/containers-storage.conf"
  if [[ $MODE == forced ]]; then echo mount_program >> "$root/containers-storage.conf"; fi
  printf '%s' "$FLAG" > "$overlay/.has-mount-program"
  local cache=$root/containers-storage/run/containers/overlay
  mkdir -p "$cache"
  if [[ $MODE == linked ]]; then
    ln -s "$root/containers-storage.conf" "$cache/overlay-true"
  else
    echo 'unable to create kernel-style whiteout: invalid-private-detail' > "$cache/overlay-false"
    if [[ $MODE == dangling ]]; then ln -s absent "$cache/overlay-true"; fi
  fi
  if [[ $MODE != info ]]; then echo FROM > "$root/container-storage-probe/Containerfile"; fi
  return 37
}
if [[ $MODE == stale ]]; then mkdir "$CI_TEMP_DIR/forge-ci-buildah-123"; fi
` + script)
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != tc.status || (err == nil) != (tc.status == 0) {
			t.Fatalf("%+v: setup status changed: %v", tc, err)
		}
		text := string(out)
		if tc.mode == "unmounted" {
			if strings.Contains(text, "called") {
				t.Fatal("setup ran without a scratch mount")
			}

			continue
		}
		markers := (live.RunResult{Details: text}).FailureMarkers()
		if (tc.mode == "linked" || tc.mode == "dangling") && !strings.Contains(markers, "STORAGE_NATIVE:unknown") {
			t.Fatalf("trusted linked overlay cache: %s", markers)
		}
		if strings.Contains(markers, "STORAGE_NATIVE:whiteout") != (tc.mode == "retry" || tc.mode == "info") {
			t.Fatalf("%+v: wrong native overlay diagnostic: %s", tc, markers)
		}
		if strings.Contains(text, "invalid-") || !strings.Contains(markers, "STORAGE_FS:other") ||
			!strings.Contains(markers, "STORAGE_UID:") || !strings.Contains(markers, "FUSE:") {
			t.Fatalf("%+v: unexpected scratch diagnostics: %s", tc, markers)
		}
		if tc.status == 0 {
			if strings.Contains(text, "STORAGE_MOUNT_PROGRAM:") || strings.Contains(text, "STORAGE_PROBE:") {
				t.Fatal("failure diagnostics on successful setup")
			}
		} else if !strings.Contains(markers, "STORAGE_MOUNT_PROGRAM:"+tc.program) || !strings.Contains(markers, "STORAGE_PROBE:"+tc.probe) {
			t.Fatalf("%+v: unexpected retry diagnostics: %s", tc, markers)
		}
	}
}

func checkStorageHandoff(t *testing.T, script string) {
	t.Helper()
	mount := t.TempDir()
	dir := filepath.Join(mount, "store")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	graph := filepath.Join(dir, "containers-storage", "graph")
	runtimeDir := filepath.Join(dir, "containers-storage", "run")
	run := filepath.Join(runtimeDir, "containers")
	conf, tmp := filepath.Join(dir, "storage.conf"), filepath.Join(dir, "container-tmp")
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		driver, config, temp, scratch, graph, backing, runRoot string
		ok                                                     bool
	}{
		{"overlay", conf, tmp, mount, graph, mount, run, true},
		{"vfs", conf, tmp, mount, graph, mount, run, false},
		{"overlay", "", tmp, mount, graph, mount, run, false},
		{"overlay", conf, dir, mount, graph, mount, run, false},
		{"overlay", conf, tmp, "", graph, mount, run, false},
		{"overlay", conf, tmp, mount, dir, mount, run, false},
		{"overlay", conf, tmp, mount, graph, "/", run, false},
		{"overlay", conf, tmp, mount, graph, "", run, false},
		{"overlay", conf, tmp, mount, graph, mount, "/tmp/containers", false},
	} {
		cmd := exec.CommandContext(t.Context(), "bash")
		cmd.Env = []string{"EXPECTED_CONF=" + conf, "CONTAINERS_STORAGE_CONF=" + tc.config, "TMPDIR=" + tc.temp, "GITHUB_SHA=head", "DRIVER=" + tc.driver,
			"CI_TEMP_DIR=" + tc.scratch, "GRAPH=" + tc.graph, "BACKING=" + tc.backing,
			"XDG_RUNTIME_DIR=" + runtimeDir, "RUN_ROOT=" + tc.runRoot}
		cmd.Stdin = strings.NewReader(`buildah() {
  case "$*" in
    "info --format {{.store.GraphDriverName}}:{{.store.GraphRoot}}:{{.store.RunRoot}}") echo "$DRIVER:$GRAPH:$RUN_ROOT" ;;
    *) return 1 ;;
  esac
}
mountpoint() { [[ -n "$BACKING" && "$3" == "$CI_TEMP_DIR" ]]; }
findmnt() { [[ "$5" == "$GRAPH" ]] && echo "$BACKING"; }
` + script)
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.ok || strings.Contains(string(out), "STORAGE_OK:overlay:head") != tc.ok {
			t.Fatalf("unexpected storage verification for %+v: %v: %s", tc, err, out)
		}
	}
}
