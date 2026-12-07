// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package forgejoguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

const (
	lenderExample = "examples/runner-lender/github-actions/lend-runner.yml"
	lendScript    = "scripts/runner-lender/lend-forgejo-runner.sh"

	// containerRunnerVariable is what a job that runs Buildah or Podman selects
	// its runner by. A pool that shares its kernel denies the user namespaces
	// they need, so these jobs never default to CI_RUNNER_LABEL.
	containerRunnerVariable = "CI_RUNNER_LABEL_CONTAINER"
	requestRunnerVerb       = "platform request-runner"
)

// containerBuildingActions are the layer's actions that run Buildah or Podman.
var containerBuildingActions = regexp.MustCompile(`/\.forgejo/actions/(setup-buildah|setup-image-builder)@`)

// forgejoExampleWorkflows lists the signer example and every ecosystem example's
// Forgejo workflows.
func forgejoExampleWorkflows(t *testing.T) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(reporoot.Path(t), "examples", "*", "forgejo", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}

	workflows := make([]string, 0, 1+len(matches))
	workflows = append(workflows, signerImageExample)

	for _, match := range matches {
		relative, relErr := filepath.Rel(reporoot.Path(t), match)
		if relErr != nil {
			t.Fatal(relErr)
		}

		workflows = append(workflows, filepath.ToSlash(relative))
	}

	slices.Sort(workflows)

	return slices.Compact(workflows)
}

func jobRunsStep(target job, text string) bool {
	return slices.ContainsFunc(target.steps(), func(step ast.Node) bool {
		return strings.Contains(scalarString(mappingValue(step, "run")), text)
	})
}

// A job that builds container images runs on the container runners, lent or
// the installation's own, never on the plain pool, and it waits for the job
// that requested a lent runner. The request job itself runs on the pool: it
// is what makes the lent runner exist.
func TestContainerBuildingJobs_RunOnContainerRunnersAfterRequestingOne(t *testing.T) {
	t.Parallel()

	for _, relative := range forgejoExampleWorkflows(t) {
		parsed := loadWorkflow(t, relative)

		requesters := make([]string, 0, 1)

		for name, target := range parsed.jobs {
			if jobRunsStep(target, requestRunnerVerb) {
				requesters = append(requesters, name)

				if !strings.Contains(target.runsOn(), "vars.CI_RUNNER_LABEL)") {
					t.Errorf("%s: job %s requests a runner but does not run on the pool (CI_RUNNER_LABEL): %q", relative, name, target.runsOn())
				}
			}
		}

		for name, target := range parsed.jobs {
			builds := slices.ContainsFunc(target.steps(), func(step ast.Node) bool {
				return containerBuildingActions.MatchString(scalarString(mappingValue(step, "uses")))
			})
			if !builds {
				continue
			}

			if !strings.Contains(target.runsOn(), containerRunnerVariable) {
				t.Errorf("%s: job %s runs Buildah on %q, want a %s runner", relative, name, target.runsOn(), containerRunnerVariable)
			}

			if !slices.ContainsFunc(jobNeeds(target), func(need string) bool { return slices.Contains(requesters, need) }) {
				t.Errorf("%s: job %s builds images without waiting for a job that runs `%s`", relative, name, requestRunnerVerb)
			}
		}
	}
}

// The lender's token is the request job's only secret. It reaches the engine
// over stdin and is cleared from the environment the engine inherits, so no
// argv and no child process carries it.
func TestRequestRunnerSteps_PassTheLenderTokenOverStdinOnly(t *testing.T) {
	t.Parallel()

	secret := regexp.MustCompile(`secrets\.[A-Za-z0-9_]+`)

	found := 0

	for _, relative := range forgejoExampleWorkflows(t) {
		parsed := loadWorkflow(t, relative)

		for name, target := range parsed.jobs {
			if !jobRunsStep(target, requestRunnerVerb) {
				continue
			}

			found++

			anyString(target.node, func(value string) bool {
				for _, reference := range secret.FindAllString(value, -1) {
					if reference != "secrets.CI_RUNNER_LENDER_TOKEN" {
						t.Errorf("%s: job %s reads %s; a request job holds the lender token and nothing else", relative, name, reference)
					}
				}

				return false
			})

			for _, step := range target.steps() {
				run := scalarString(mappingValue(step, "run"))
				if !strings.Contains(run, requestRunnerVerb) {
					continue
				}

				if !strings.Contains(run, `printf '%s' "${CI_RUNNER_LENDER_TOKEN}" |`) || !strings.Contains(run, "CI_RUNNER_LENDER_TOKEN=''") || !strings.Contains(run, "--token-file -") {
					t.Errorf("%s: job %s must pipe the lender token to --token-file - and clear it from the engine's environment:\n%s", relative, name, run)
				}
			}
		}
	}

	if found == 0 {
		t.Fatal("no example requests a runner; the guard has drifted")
	}
}

// The inventory credential never reaches the worker, and the registration
// token never reaches the hosted inventory job.
func TestLenderExampleLends_SeparatesInventoryAndRegistration(t *testing.T) {
	t.Parallel()

	document := loadDocument(t, lenderExample)
	parsed := loadWorkflow(t, lenderExample)

	if permissions := mappingValue(document, "permissions"); permissions == nil || len(mappingEntries(permissions)) != 0 {
		t.Error("the lender needs nothing from GitHub: permissions must be the empty mapping")
	}

	dispatch := mappingValue(mappingValue(document, "on"), "workflow_dispatch")
	inputs := mappingValue(dispatch, "inputs")

	// Every forge-ci sends a Linux request as arch, so the input stays;
	// platform carries the others. Neither is required: a request sends one.
	names := make([]string, 0, 3)
	for _, entry := range mappingEntries(inputs) {
		names = append(names, scalarString(entry.Key))
	}

	if !slices.Equal(names, []string{"arch", "platform", "ttl-minutes"}) {
		t.Errorf("inputs are %v, want arch, platform and ttl-minutes; labels and machines are the lender's configuration, never a request input", names)
	}

	for _, name := range []string{"arch", "platform"} {
		if input := mappingValue(inputs, name); scalarString(mappingValue(input, "required")) != "false" {
			t.Errorf("input %s must be optional: a request sends arch or platform", name)
		}
	}

	inventory, hasInventory := parsed.jobs["inventory"]
	if len(parsed.jobs) != 2 || !hasInventory {
		t.Fatalf("the lender must have separate inventory and lending jobs")
	}

	if inventory.runsOn() != "ubuntu-24.04" || scalarString(mappingValue(inventory.node, "environment")) != "forgejo-lending-inventory" || len(inventory.steps()) != 1 {
		t.Fatal("inventory must run one read-only step in its separate hosted environment")
	}

	selection := inventory.steps()[0]
	if scalarString(mappingValue(mappingValue(selection, "env"), "INVENTORY_TOKEN")) != "${{ secrets.LENDER_INVENTORY_TOKEN }}" || scalarString(mappingValue(selection, "uses")) != "" {
		t.Fatal("inventory must use the dedicated credential without running an action")
	}

	if anyString(inventory.node, func(v string) bool { return strings.Contains(v, "FORGEJO_RUNNER_REGISTRATION_TOKEN") }) {
		t.Fatal("the hosted inventory must not receive the registration token")
	}

	for name, target := range parsed.jobs {
		if name == "inventory" {
			continue
		}

		if got := scalarString(mappingValue(target.node, "environment")); got != "forgejo-lending" {
			t.Errorf("job %s must use the forgejo-lending environment, got %q", name, got)
		}

		steps := target.steps()
		if len(steps) != 4 {
			t.Fatalf("job %s has %d steps, want request check, reachability check, fetch and registration", name, len(steps))
		}

		probe := scalarString(mappingValue(steps[1], "run"))
		for _, required := range []string{"/api/v1/version", "--disable", "--proto '=https'", "--noproxy '*'", "--max-time 15", "--max-filesize 4096", `test "$status" = 200`, "jq --exit-status"} {
			if !strings.Contains(probe, required) {
				t.Errorf("reachability check before registration lacks %q", required)
			}
		}

		for _, step := range steps[:3] {
			if anyString(step, func(value string) bool { return strings.Contains(value, "secrets.FORGEJO_RUNNER_REGISTRATION_TOKEN") }) {
				t.Errorf("job %s gives the registration token to a step before registration", name)
			}
		}

		selectors := sequenceValues(mappingValue(target.node, "runs-on"))
		if len(selectors) != 2 || scalarString(selectors[0]) != "self-hosted" || scalarString(selectors[1]) != "${{ needs.inventory.outputs.runner-label }}" {
			t.Errorf("job %s must require the self-hosted label and the verified unique label", name)
		}

		if scalarString(mappingValue(target.node, "needs")) != "inventory" || !strings.Contains(scalarString(mappingValue(target.node, "if")), "needs.inventory.result == 'success'") {
			t.Errorf("job %s must require a successful inventory gate before scheduling", name)
		}

		if first := mappingValue(sequenceValues(mappingValue(target.node, "steps"))[0], "name"); scalarString(first) != "Check the request" {
			t.Errorf("job %s must check the request before it fetches or runs anything, first step is %q", name, scalarString(first))
		}

		if !anyString(target.node, func(v string) bool { return strings.Contains(v, `if [ -z "${MACHINE_LABELS}" ]; then`) }) {
			t.Errorf("job %s must refuse a platform its machine table does not lend", name)
		}

		if scalarString(mappingValue(mappingValue(steps[3], "env"), "RUNNER_LABELS")) != "${{ needs.inventory.outputs.forgejo-labels }}" ||
			!strings.Contains(scalarString(mappingValue(steps[0], "run")), `[[ "$ACTUAL_RUNNER" != "$EXPECTED_RUNNER" ]]`) {
			t.Errorf("job %s must recheck the selected worker name and register with the verified Forgejo labels", name)
		}

		if anyString(target.node, func(v string) bool { return strings.Contains(v, "LENDER_INVENTORY_TOKEN") }) {
			t.Error("the lent worker must not receive the inventory credential")
		}

		for _, step := range target.steps() {
			if uses := scalarString(mappingValue(step, "uses")); uses != "" {
				t.Errorf("job %s uses %q; the lender runs no action", name, uses)
			}
		}

		fetch := scalarString(mappingValue(steps[2], "run"))
		for _, required := range []string{`mktemp -d "${RUNNER_TEMP:?}/lender.XXXXXXXX"`, "GIT_ALLOW_PROTOCOL=https", "http.followRedirects=false", "checkout --quiet --detach FETCH_HEAD", `test "$(git rev-parse HEAD)" = "${ENGINE_REF}"`, `git remote add origin "${FORGEJO_INSTANCE_URL:?}/${ENGINE_REPOSITORY:?}"`} {
			if !strings.Contains(fetch, required) {
				t.Errorf("job %s pinned source fetch lacks %q", name, required)
			}
		}

		if !jobRunsStep(target, "sudo --preserve-env=FORGEJO_INSTANCE_URL,FORGEJO_RUNNER_REGISTRATION_TOKEN,RUNNER_LABELS,LEND_TTL_MINUTES") || !jobRunsStep(target, "bash "+lendScript) {
			t.Errorf("job %s must run %s with exactly the lending environment preserved", name, lendScript)
		}
	}

	secret := regexp.MustCompile(`secrets\.[A-Za-z0-9_]+`)

	anyString(document, func(value string) bool {
		for _, reference := range secret.FindAllString(value, -1) {
			if reference != "secrets.FORGEJO_RUNNER_REGISTRATION_TOKEN" && reference != "secrets.LENDER_INVENTORY_TOKEN" {
				t.Errorf("the lender reads unexpected secret %s", reference)
			}
		}

		return false
	})
}

func TestLenderExampleLends_InventoryRefusesUnavailableWorkers(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("requires %s to exercise the workflow's inventory step offline", tool)
		}
	}

	workflow := loadWorkflow(t, lenderExample)
	step := runScript(workflow.jobs["inventory"].steps()[0])

	const (
		worker = `{"id":42,"name":"macos-runner","status":"online","busy":false,"labels":[{"name":"self-hosted"},{"name":"macOS"},{"name":"ARM64"},{"name":"lend-macos-42"}]}`
		table  = `{"darwin/arm64":{"runner-id":42,"runner-name":"macos-runner","github-label":"lend-macos-42","labels":"gh-macos,arch=arm64"}}`
	)
	for _, tc := range []struct{ name, machine, inventory, want string }{
		{"approved", table, `{"total_count":1,"runners":[` + worker + `]}`, "runner-label=lend-macos-42\nrunner-name=macos-runner\nforgejo-labels=gh-macos,arch=arm64\n"},
		{"missing table", "{}", `{"total_count":1,"runners":[` + worker + `]}`, ""},
		{"busy", table, `{"total_count":1,"runners":[` + strings.Replace(worker, `"busy":false`, `"busy":true`, 1) + `]}`, ""},
		{"offline", table, `{"total_count":1,"runners":[` + strings.Replace(worker, `"online"`, `"offline"`, 1) + `]}`, ""},
		{"wrong ID", table, `{"total_count":1,"runners":[` + strings.Replace(worker, `"id":42`, `"id":43`, 1) + `]}`, ""},
		{"wrong name", table, `{"total_count":1,"runners":[` + strings.Replace(worker, `"macos-runner"`, `"other-runner"`, 1) + `]}`, ""},
		{"wrong architecture", table, `{"total_count":1,"runners":[` + strings.Replace(worker, `"ARM64"`, `"X64"`, 1) + `]}`, ""},
		{"duplicate label", table, `{"total_count":2,"runners":[` + worker + `,` + strings.Replace(worker, `"id":42`, `"id":43`, 1) + `]}`, ""},
		{"incomplete inventory", table, `{"total_count":2,"runners":[` + worker + `]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			receipt := filepath.Join(t.TempDir(), "output")
			// No network or real credentials: curl is replaced before invoking the unchanged step.
			cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-c", `curl() { IFS= read -r header; [[ "$header" == 'Authorization: Bearer fake_token' ]] || return 1; printf '%s\n' "$INVENTORY"; }`+"\n"+step)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "ARCH=", "PLATFORM=darwin/arm64", "GITHUB_REPOSITORY=example/lender", "GITHUB_SERVER_URL=https://github.com", "GITHUB_API_URL=https://api.github.com", "INVENTORY_TOKEN=fake_token", "GITHUB_OUTPUT=" + receipt, "MACHINE_TABLE=" + tc.machine, "INVENTORY=" + tc.inventory}

			out, err := cmd.CombinedOutput()
			if tc.want == "" {
				if err == nil {
					t.Fatal("an unapproved or unavailable worker was accepted")
				}

				if _, err := os.Stat(receipt); !os.IsNotExist(err) {
					t.Fatalf("refusal must not emit a scheduling output: %v", err)
				}

				return
			}

			if err != nil {
				t.Fatalf("approved worker rejected: %v: %s", err, out)
			}

			got, err := os.ReadFile(receipt)
			if err != nil || string(got) != tc.want {
				t.Fatalf("output = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestLenderExampleRefusesOtherHostsBeforeInventory(t *testing.T) {
	t.Parallel()

	step := runScript(loadWorkflow(t, lenderExample).jobs["inventory"].steps()[0])
	for _, env := range [][]string{
		{"GITHUB_SERVER_URL=https://git.example.test", "GITHUB_API_URL=https://git.example.test/api/v3"},
		{"GITHUB_SERVER_URL=https://github.com", "GITHUB_API_URL=https://git.example.test/api/v3"},
		nil,
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-c", `curl() { echo 'unexpected inventory request'; return 1; }`+"\n"+step)

		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "ARCH=amd64", "PLATFORM=", "INVENTORY_TOKEN=fake_token"}, env...)

		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "supports GitHub.com only") || strings.Contains(string(out), "unexpected inventory request") {
			t.Fatalf("inventory host refusal: %v: %s", err, out)
		}
	}
}

// The lending script registers an ephemeral runner as a dedicated unprivileged
// user under a clean environment, so the job it hosts sees neither the
// credentials of the process that started the machine nor root.
func TestLendScriptRegistersEphemeralAsAnUnprivilegedUser_WithACleanEnvironment(t *testing.T) {
	t.Parallel()

	body, err := os.ReadFile(filepath.Join(reporoot.Path(t), lendScript))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"register --no-interactive --ephemeral",
		"one-job --wait",
		`sudo -u "$LENDER_USER" env -i`,
		"useradd --create-home",
		// A Mac's lender is a hidden dscl user; on either kind of machine the
		// starter's home is closed to it before the runner registers.
		`dscl . -create "/Users/${LENDER_USER}"`,
		`dscl . -create "/Users/${LENDER_USER}" Password '*'`,
		"close_starter_home",
		`fail "the lender's user can still read ${home}"`,
		// The TTL bounds the wait for a job, never a job that has started.
		`! runner_claimed_task "$runner_log"`,
		`kill -INT "$runner_pid"`,
		"install-forgejo-runner.sh",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("%s lacks %q", lendScript, want)
		}
	}
}
