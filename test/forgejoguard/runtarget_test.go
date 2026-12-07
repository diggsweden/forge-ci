// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package forgejoguard

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"
)

// authorityVerbs act with release, deletion or checkout authority on the
// run's repository. In the files below each names its repository and server
// on the command line, from the forge's own context: a REPOSITORY, CI_REPO or
// GitLab name in the job's environment must not move what they act on.
func authorityVerbs() []string {
	return []string{
		"platform checkout", "release publish", "release asset-retention", "validate published",
		"publish forge-packages", "container base-images sign", "container base-images prune",
		"container release-images plan", "container release-images fetch-inputs",
		"container release-images build", "container release-images publish",
		"report pr", "report pr-comment",
	}
}

// runTargetBindings are the variables a pin may read, and the context
// expression each must be bound to: the workflow env for the reusable
// workflows, the step env for the composite actions.
func runTargetBindings() map[string]string {
	return map[string]string{
		"FORGEJO_REPO":   "${{ forgejo.repository }}",
		"FORGEJO_SERVER": "${{ forgejo.server_url }}",
		"RUN_REPOSITORY": "${{ github.repository }}",
		"RUN_SERVER_URL": "${{ github.server_url }}",
	}
}

var (
	engineCall = regexp.MustCompile(`run_forge_ci\s+([a-z][a-z-]*(?:\s+[a-z][a-z-]*){0,2})`)
	flagPin    = regexp.MustCompile(`--(repository|server-url) "\$\{([A-Z_]+):\?\}"`)
)

func TestAuthoritySteps_PinTheRunsOwnRepositoryAndServer(t *testing.T) {
	t.Parallel()

	files := map[string]bool{ // path: is a composite action
		".forgejo/workflows/sign-and-publish-release.yml": false,
		".forgejo/workflows/sign-container-images.yml":    false,
		".forgejo/workflows/release-images.yml":           false,
		".forgejo/actions/checkout-consumer/action.yml":   true,
		".forgejo/actions/prune-base-images/action.yml":   true,
		".forgejo/actions/pr-check-results/action.yml":    true,
	}

	for path, action := range files {
		var (
			steps     []ast.Node
			globalEnv ast.Node
		)

		if action {
			steps = actionSteps(t, path)
		} else {
			wf := loadWorkflow(t, path)
			globalEnv = wf.env

			for _, j := range wf.jobs {
				steps = append(steps, j.steps()...)
			}
		}

		calls := 0

		for _, step := range steps {
			script := strings.ReplaceAll(runScript(step), "\\\n", " ")
			for line := range strings.SplitSeq(script, "\n") {
				for _, match := range engineCall.FindAllStringSubmatch(line, -1) {
					verb := strings.Join(strings.Fields(match[1]), " ")

					if !slices.ContainsFunc(authorityVerbs(), func(v string) bool { return verb == v || strings.HasPrefix(verb, v+" ") }) {
						continue
					}

					calls++

					checkRunTarget(t, path, step, globalEnv, verb, line)
				}
			}
		}

		if calls == 0 {
			t.Errorf("%s: no authority engine call found; the guard reads nothing", path)
		}
	}
}

func checkRunTarget(t *testing.T, path string, step, globalEnv ast.Node, verb, line string) {
	t.Helper()

	pinned := map[string]string{}
	for _, pin := range flagPin.FindAllStringSubmatch(line, -1) {
		pinned[pin[1]] = pin[2]
	}

	for _, flag := range []string{"repository", "server-url"} {
		variable, ok := pinned[flag]
		if !ok {
			t.Errorf("%s: %s passes no --%s from the forge's own context", path, verb, flag)

			continue
		}

		want, known := runTargetBindings()[variable]
		if !known {
			t.Errorf("%s: %s takes --%s from $%s, not from the forge's own context", path, verb, flag, variable)

			continue
		}

		bound := scalarString(mappingValue(mappingValue(step, "env"), variable))
		if bound == "" && globalEnv != nil {
			bound = scalarString(mappingValue(globalEnv, variable))
		}

		if bound != want {
			t.Errorf("%s: %s reads $%s, bound to %q, want %q", path, verb, variable, bound, want)
		}
	}
}
