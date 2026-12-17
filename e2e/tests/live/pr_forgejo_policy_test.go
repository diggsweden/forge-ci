// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func buildPRFiles(t *testing.T, layer live.PublishedLayer, image string, enforce bool) map[string]string {
	t.Helper()
	// The tag-only workflow is checked statically. Its signing inputs are
	// inert and the consumer receives no release secrets.
	in := releaseInputs{layer: layer, kind: "go", artifact: "e2e-go-cli", image: image, signer: layer.Host + "/fixture/signer@sha256:" + strings.Repeat("b", 64), keyHash: strings.Repeat("a", 64)}

	return map[string]string{
		".forgejo/workflows/pullrequest.yml":      live.ForgejoBuildPR(layer, image, enforce),
		".forgejo/workflows/release-workflow.yml": in.forgejo(t, nil),
		"main.go": `package main
import "fmt"
var version, commit string
func greeting() string { return "hello from forge-ci-e2e" }
func main() { fmt.Println(version, commit) }
`,
	}
}

func TestOfflineConsumerPRIsolation(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("set FORGE_CI_TEST_BINARY to validate the consumer's release isolation")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	sha, err := exec.CommandContext(workContext(t), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	layer := live.PublishedLayer{SHA: strings.TrimSpace(string(sha)), Host: "lab.invalid", OwnerRepo: "lab/fci-layer", WebBaseURL: "https://lab.invalid", RunnerTags: []string{"restricted-v2"}}
	dir := t.TempDir()
	workflows := filepath.Join(dir, ".forgejo/workflows")
	if err = os.MkdirAll(workflows, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range buildPRFiles(t, layer, live.DefaultGoJobImage, true) {
		if err = os.WriteFile(filepath.Join(dir, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// #nosec G702 -- operator-selected test binary with fixed validation arguments.
	cmd := exec.CommandContext(workContext(t), binary, "validate", "isolation", "--workflows-dir", workflows, "--single-pin-subject", layer.OwnerRepo, "--contract-root", root)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FORGE_CI_PROVIDER=forgejo", "FORGEJO_SERVER_URL="+layer.WebBaseURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("validate consumer isolation: %v: %s", err, out)
	}
}

const missingLinter = "ERROR: nanolinter is not on PATH: run this job in a nanolinter image, or on a runner that provides it"

func refusedBeforeLintPolicy(log string) bool {
	return regexp.MustCompile(`(?m)`+regexp.QuoteMeta(missingLinter)+`\r?$`).MatchString(log) &&
		!strings.Contains(log, "Enforcement policy default-sha256:")
}

func TestOfflineMissingLinter_Refusal(t *testing.T) {
	for _, tc := range []struct {
		name, log string
		want      bool
	}{
		{"runner_prefix", "12:00 " + missingLinter + "\r\nnext line", true},
		{"echoed_command", "echo '" + missingLinter + "'\n", false},
		{"policy_reached", missingLinter + "\nEnforcement policy default-sha256: abc", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if refusedBeforeLintPolicy(tc.log) != tc.want {
				t.Fatalf("want refusal before policy: %t", tc.want)
			}
		})
	}
}

func TestForgejoLayer_QualityPolicy(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		image := goJobImage(t)
		for _, mode := range []string{"report", "enforce"} {
			t.Run(liveCase(t, "missing-linter-"+mode), func(t *testing.T) {
				spec := consumerPR(t, map[string]string{
					".forgejo/workflows/pullrequest.yml": live.ForgejoLintPR(layer, image, mode == "enforce"),
				})
				spec.RepoOpts = opts
				spec.RejectionReason = missingLinter
				run := runQualityGate(t, d, spec, missingLinter)
				// The gate is the only failed task; its dependent never started.
				if !refusedBeforeLintPolicy(run.Details) {
					t.Fatal("expected the missing nanolinter diagnostic before any policy decision")
				}
			})
		}
		for _, tc := range []struct {
			name, statement, diagnostic, evidence string
			enforce, blocked                      bool
		}{
			{name: "clean"},
			{"report", `t.Fatal("controlled assertion")`, "controlled assertion", "application-tests result=findings count=1 enforcement=false source=flag", false, false},
			{"enforce", `t.Fatal("controlled assertion")`, "controlled assertion", "--- FAIL: TestPolicy", true, true},
			{"compile", `enforcementCompileError(t)`, "undefined: enforcementCompileError", "application-tests result=not-waivable enforcement=false source=flag", false, true},
			// Enforcement passes through Go's failure without evaluating a waiver.
			{"compile-enforce", `enforcementCompileError(t)`, "undefined: enforcementCompileError", "[build failed]", true, true},
		} {
			t.Run(liveCase(t, tc.name), func(t *testing.T) {
				spec := consumerPR(t, buildPRFiles(t, layer, image, tc.enforce))
				spec.RepoOpts = opts
				if tc.statement == "" {
					runQualityGate(t, d, spec)

					return
				}
				spec.Trigger.HeadChanges["policy_test.go"] = fmt.Sprintf(`package main
import "testing"
func TestPolicy(t *testing.T) { %s }
`, tc.statement)
				if tc.blocked {
					spec.RejectionReason = tc.diagnostic
				}
				runQualityGate(t, d, spec, tc.diagnostic, tc.evidence)
			})
		}
	})
}

func TestForgejoLayer_LintFinding(t *testing.T) {
	forForgejoConsumer(t, func(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, opts live.RepoOpts) {
		t.Helper()
		image := pinnedImage(t, "NANOLINTER_IMAGE")
		for _, mode := range []string{"report", "enforce"} {
			t.Run(liveCase(t, mode), func(t *testing.T) {
				enforce := mode == "enforce"
				spec := consumerPR(t, map[string]string{
					".forgejo/workflows/pullrequest.yml": live.ForgejoLintPR(layer, image, enforce),
					"nanolinter.toml":                    "[verify]\nchecks = [\"go-vet\"]\n",
				})
				spec.RepoOpts = opts
				spec.Trigger.HeadChanges["lint.go"] = `package main
func controlledLintFinding() int {
	value := 1
	value = value
	return value
}
`
				const finding = "self-assignment of value"
				if enforce {
					spec.RejectionReason = finding
				}
				run := runUnpublished(t, d, spec, "forge-ci-pr-lint-results")
				receipt := fmt.Sprintf("lint result=findings count=1 enforcement=%t source=flag", enforce)
				if err := d.VerifyQualityGate(workContext(t), run, layer.RunnerTags, false, finding, receipt, "vulnerabilities result=clean count=0"); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
}
