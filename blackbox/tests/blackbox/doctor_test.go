// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later
//go:build blackbox

// `forge-ci doctor` JSON reports, manifest discovery and setup checks:
// the keyless signing recommendation
// (gpg + a keyless-capable forge) and the SSH git-signing allowlist
// check. Both are non-failing (warnings/advisories) so doctor exits 0 —
// and two failing checks pin the other side of that boundary, so a
// doctor that stopped looking at anything could not pass this file. The
// negative controls (no recommendation on a keyless repo, OK with an
// allowlist) are unit tests in forge-ci's internal/app/doctor.
package blackbox

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Compare the union of array element paths, ignoring check order and count.
// Keep kinds in the key so mixed types cannot mask a schema change.
func doctorShape(shape map[string]bool, path string, value any) {
	switch v := value.(type) {
	case map[string]any:
		shape[path+":object"] = true
		for key, child := range v {
			doctorShape(shape, path+"/"+key, child)
		}
	case []any:
		shape[path+":array"] = true
		for _, child := range v {
			doctorShape(shape, path+"[]", child)
		}
	default:
		shape[fmt.Sprintf("%s:%T", path, v)] = true
	}
}

func doctorReport(t *testing.T, dir, forge string) map[string]any {
	t.Helper()
	stdout, stderr, code := run(t, runOpts{dir: dir, env: map[string]string{"FORGE_CI_PROVIDER": forge}}, "doctor", "--format", "json")
	var report map[string]any
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("%s: invalid report (exit %d): %v: %s", forge, code, err, stderr)
	}

	// A bare root can fail unrelated checks even when derivation succeeds.
	// The exit status and failure total must agree with the entire report.
	checks, ok := report["checks"].([]any)
	if !ok {
		t.Fatalf("%s: missing checks array: %s", forge, stdout)
	}
	failures := 0
	for _, entry := range checks {
		check, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("%s: invalid check: %v", forge, entry)
		}
		if check["severity"] == "fail" {
			failures++
		}
	}
	wantExit := 0
	if failures > 0 {
		wantExit = exitValidation
	}
	if report["failures"] != float64(failures) || code != wantExit {
		t.Errorf("%s: %d failing checks, reported %v failures, exit %d (want %d)", forge, failures, report["failures"], code, wantExit)
	}

	return report
}

func TestDoctor_AutoDerive_ReadsOneRootManifestAndRefusesAPolyglotRoot(t *testing.T) {
	t.Parallel()

	const goMod = "module example.invalid/autoderive-canary\n\ngo 1.27.4\n"
	const cargo = "[package]\nname = \"autoderive-canary\"\nversion = \"0.1.0\"\nedition = \"2021\"\n"
	for _, forge := range []string{"github", "gitlab", "forgejo", "local"} {
		for _, tc := range []struct {
			name, severity string
			manifests      map[string]string
			messages       []string
		}{
			{"one-manifest", "ok", map[string]string{"go.mod": goMod}, []string{
				`no .forge-ci/artifacts.yml; using the go artifact "autoderive-canary" derived from the root manifest (write the file to configure more)`,
			}},
			{"polyglot-root", "fail", map[string]string{"go.mod": goMod, "Cargo.toml": cargo}, []string{
				"multiple manifests at root: Cargo.toml, go.mod",
				"Cannot auto-derive — a polyglot repo needs an explicit artifacts.yml.",
			}},
		} {
			t.Run(forge+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeDoctorWorkflow(t, dir)
				for name, body := range tc.manifests {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				report := doctorReport(t, dir, forge)
				if tc.severity == "ok" && report["failures"] != float64(0) {
					t.Errorf("single-manifest control failed: %v", report["checks"])
				}
				env, _ := report["environment"].(map[string]any)
				if env["forge_api"] != forge {
					t.Fatalf("unexpected environment: %v", env)
				}
				const name = "configuration auto-derives"
				found := 0
				checks, _ := report["checks"].([]any)
				for _, entry := range checks {
					check, _ := entry.(map[string]any)
					if check["name"] != name {
						continue
					}
					found++
					if check["severity"] != tc.severity {
						t.Errorf("%q severity = %v, want %s", name, check["severity"], tc.severity)
					}
					message, _ := check["message"].(string)
					for _, want := range tc.messages {
						assertContains(t, name, message, want)
					}
				}
				if found != 1 {
					t.Errorf("got %d %q checks, want one: %v", found, name, checks)
				}
			})
		}
	}
}

func TestDoctor_NoGitHubAnnotationsOnOtherRunners(t *testing.T) {
	t.Parallel()

	command := regexp.MustCompile(`::(error|warning|notice|group|endgroup)(::| )`)
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{"forgejo", map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true"}},
		{"gitlab", map[string]string{"GITLAB_CI": "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := run(t, runOpts{dir: t.TempDir(), env: tc.env}, "doctor")
			if code != exitValidation {
				t.Fatalf("doctor in empty workspace exited %d, want validation failure: %s", code, stderr)
			}
			assertContains(t, "doctor report", stdout+stderr, "artifacts.yml present")
			if command.MatchString(stdout) || command.MatchString(stderr) {
				t.Errorf("unexpected GitHub workflow command: stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

func TestDoctor_ProviderReportContract(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var baseline map[string]bool
	for _, forge := range []string{"github", "gitlab", "forgejo", "local"} {
		report := doctorReport(t, dir, forge)
		env, _ := report["environment"].(map[string]any)
		if env["forge_api"] != forge || env["runner"] != "local" {
			t.Fatalf("%s: unexpected environment: %v", forge, env)
		}
		caps, _ := env["capabilities"].(map[string]any)
		want := map[string]any{
			"sarif_upload": forge == "github", "attestation": forge == "github",
			"release_assets": forge != "local", "mints_oidc_token": forge != "local",
			"run_artifacts":             forge == "github" || forge == "forgejo",
			"keyless_oidc":              forge == "github" || forge == "gitlab",
			"container_tag_deletion":    forge == "gitlab" || forge == "forgejo",
			"container_package_listing": forge == "gitlab" || forge == "forgejo",
		}
		if !maps.Equal(caps, want) {
			t.Errorf("%s: capabilities %v, want %v", forge, caps, want)
		}
		shape := make(map[string]bool)
		doctorShape(shape, "", report)
		if !shape["/checks[]/name:string"] || !shape["/checks[]/severity:string"] {
			t.Fatalf("%s: missing diagnostic fields: %v", forge, shape)
		}
		if baseline == nil {
			baseline = shape
		} else if !maps.Equal(shape, baseline) {
			t.Errorf("%s: report shape %v differs from github %v", forge, shape, baseline)
		}
	}
}

// writeDoctorRepo is writeArtifactsRepo plus a CI workflow, so doctor's
// "CI workflows present" check passes and each test sees only the check it
// is about.
func writeDoctorRepo(t *testing.T, artifactsYAML string) string {
	t.Helper()

	repo := writeArtifactsRepo(t, artifactsYAML)
	writeDoctorWorkflow(t, repo)

	return repo
}

func writeDoctorWorkflow(t *testing.T, repo string) {
	t.Helper()
	workflows := filepath.Join(repo, ".github", "workflows")
	if err := os.MkdirAll(workflows, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workflows, "ci.yml"), []byte("on: push\njobs: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

}

// TestDoctor_RecommendsKeylessOnGPG verifies doctor suggests
// sigstore-keyless when the repo signs artifacts with gpg, the detected
// forge supports keyless (GitHub), and nothing publishes to a PGP-native
// registry.
func TestDoctor_RecommendsKeylessOnGPG(t *testing.T) {
	t.Parallel()

	repo := writeDoctorRepo(t, `
artifacts:
  - name: app
    project-type: go
    config:
      build-mode: artifact-first
`) // no sign block → gpg default; no maven-central publish

	stdout, stderr, code := run(t, runOpts{dir: repo, env: map[string]string{
		"GITHUB_ACTIONS":    "true",
		"GITHUB_REPOSITORY": "fixture/integration",
	}}, "doctor", "--root", ".")

	// doctor exits 0 for advisories/warnings.
	if code != 0 {
		t.Fatalf("doctor should exit 0 for advisories; got %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	// Not `strings.Contains(out, "keyless")`: doctor's capability matrix prints
	// "[yes] keyless OIDC signing (public Fulcio)" on every run
	// regardless of what the repo signs with, so that check passes with the
	// recommendation deleted. The recommendation is its own labelled check.
	out := stdout + stderr
	assertContains(t, "keyless recommendation", out, "signing method recommendation")
	assertContains(t, "names the method to move to", out, "sign.method: sigstore")
}

// TestDoctor_SSHGitSigningWarnsWithoutAllowlist verifies doctor warns
// when git-signing.method=ssh but .forge-ci/allowed_signers is
// absent (SSH-signed tags can't be verified without it).
func TestDoctor_SSHGitSigningWarnsWithoutAllowlist(t *testing.T) {
	t.Parallel()

	repo := writeDoctorRepo(t, `
artifacts:
  - name: app
    project-type: go
    config:
      build-mode: artifact-first
git-signing:
  method: ssh
`)

	stdout, stderr, code := run(t, runOpts{dir: repo, env: map[string]string{
		"GITHUB_ACTIONS":    "true",
		"GITHUB_REPOSITORY": "fixture/integration",
	}}, "doctor", "--root", ".")

	// The allowlist check is a warning, not a failure.
	if code != 0 {
		t.Fatalf("doctor should exit 0 (warning, not fail); got %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	// The warning line itself, not the file name: doctor names allowed_signers
	// in the check's OK line and in its hint too, so the bare name is printed
	// whether or not the warning fired.
	assertContains(t, "allowlist warning", stdout+stderr, "[WARN] ssh git-signing allowlist")
}

// TestDoctor_FailingCheckExitsNonZero pins the advisory/fail boundary
// from the failing side: an artifacts.yml that fails validation is a
// SeverityFail check, and doctor must exit 1 naming the count — not
// bury it in prose that exits 0 like the advisories above.
func TestDoctor_FailingCheckExitsNonZero(t *testing.T) {
	t.Parallel()

	repo := writeDoctorRepo(t, `
artifacts:
  - name: app
    project-type: go
    config:
      build-mode: artifact-first
git-signing:
  method: gitsign
`)

	stdout, stderr, code := run(t, runOpts{dir: repo, env: map[string]string{
		"GITHUB_ACTIONS":    "true",
		"GITHUB_REPOSITORY": "fixture/integration",
	}}, "doctor", "--root", ".")

	if code != exitValidation { // EX_VALIDATION: failing doctor check
		t.Fatalf("doctor with a failing check: exit %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	assertContains(t, "doctor failure count", stdout+stderr, "1 failing check(s)")
	assertContains(t, "the check that failed", stdout+stderr, "[FAIL] artifacts.yml validates")
}

// TestDoctor_NoCallingWorkflowFails: a repository with a valid artifacts.yml
// but no workflow calls nothing of Forge CI, so no check ever runs there.
// Doctor must fail on it and name the command that writes the workflows.
func TestDoctor_NoCallingWorkflowFails(t *testing.T) {
	t.Parallel()

	repo := writeArtifactsRepo(t, `
artifacts:
  - name: app
    project-type: go
    config:
      build-mode: artifact-first
`)

	stdout, stderr, code := run(t, runOpts{dir: repo, env: map[string]string{
		"GITHUB_ACTIONS":    "true",
		"GITHUB_REPOSITORY": "fixture/integration",
	}}, "doctor", "--root", ".")

	if code != exitValidation {
		t.Fatalf("doctor without a workflow: exit %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	out := stdout + stderr
	assertContains(t, "failing check", out, "[FAIL] CI workflows present")
	assertContains(t, "names the fix", out, "forge-ci init")
}
