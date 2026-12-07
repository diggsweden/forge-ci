// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlabbehavior

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/gitlabrender"
)

// childSpecs pairs each consumer component with the child pipeline's
// template its trigger includes. The child re-declares the inputs it takes
// from the parent, because GitLab gives a child pipeline only its own spec.
var childSpecs = []struct{ parent, child string }{
	{"templates/release.yml", "templates/release-jobs.yml"},
	{"templates/snapshot-images.yml", "templates/snapshot-image-jobs.yml"},
}

// specFields are what an input declaration admits; a description is text
// for consumers and is not part of what GitLab enforces. A default is
// checked apart.
var specFields = []string{"type", "regex", "options"}

// A child input of a parent input's name admits exactly what the parent's
// does: the same type, regex and options. A child that drifted would
// refuse, or let through, a value the consumer's component settled. Its
// default is the parent's or none: the parent passes the value it resolved,
// and a child input without a default refuses a trigger that forgot it.
func TestGitLabChildSpecs_DeclareTheParentsInputsAlike(t *testing.T) {
	t.Parallel()

	for _, pair := range childSpecs {
		t.Run(pair.child, func(t *testing.T) {
			t.Parallel()

			parent := gitlabrender.InputSpec(t, pair.parent)
			child := gitlabrender.InputSpec(t, pair.child)
			shared := 0

			for _, name := range sortedKeys(child) {
				declared, ok := parent[name]
				if !ok {
					continue
				}

				shared++

				for _, field := range specFields {
					if want, got := declared[field], child[name][field]; !reflect.DeepEqual(want, got) {
						t.Errorf("%s: %s %s is %s, %s has %s", name, pair.child, field, describe(got), pair.parent, describe(want))
					}
				}

				if got, set := child[name]["default"]; set && !reflect.DeepEqual(declared["default"], got) {
					t.Errorf("%s: %s default is %s, %s has %s", name, pair.child, describe(got), pair.parent, describe(declared["default"]))
				}
			}

			if shared == 0 {
				t.Fatalf("%s shares no input with %s", pair.child, pair.parent)
			}
		})
	}
}

// The release trigger passes every input release-jobs.yml declares, each a
// parent input of the same name or a fact of the component itself, and
// nothing the child does not declare.
func TestGitLabReleaseTrigger_PassesEachChildInputByItsName(t *testing.T) {
	t.Parallel()

	parent := gitlabrender.InputSpec(t, "templates/release.yml")
	child := gitlabrender.InputSpec(t, "templates/release-jobs.yml")
	passed := releaseTriggerInputs(t)

	for _, name := range sortedKeys(passed) {
		if _, ok := child[name]; !ok {
			t.Errorf("the trigger passes %s, which release-jobs.yml does not declare", name)
		}

		value := fmt.Sprint(passed[name])
		if strings.HasPrefix(value, "$[[ component.") {
			if _, ok := parent[name]; ok {
				t.Errorf("%s is both a release.yml input and the component's %s", name, value)
			}

			continue
		}

		if want := "$[[ inputs." + name + " ]]"; value != want {
			t.Errorf("the trigger passes %s as %q, want %q", name, value, want)
		}
	}

	for _, name := range sortedKeys(child) {
		if _, ok := passed[name]; !ok {
			t.Errorf("release-jobs.yml declares %s, which the trigger does not pass", name)
		}
	}
}

// releaseTriggerInputs is the inputs map of the release trigger's include
// of release-jobs.yml.
func releaseTriggerInputs(t *testing.T) map[string]any {
	t.Helper()

	for _, job := range releaseDocumentBody(t, "templates/release.yml") {
		fields, _ := job.(map[string]any)
		trigger, _ := fields["trigger"].(map[string]any)
		includes, _ := trigger["include"].([]any)

		for _, include := range includes {
			entry, _ := include.(map[string]any)
			if entry["file"] == "/templates/release-jobs.yml" {
				inputs, _ := entry["inputs"].(map[string]any)

				return inputs
			}
		}
	}

	t.Fatal("templates/release.yml has no trigger of release-jobs.yml")

	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	return keys
}

func describe(value any) string {
	if value == nil {
		return "unset"
	}

	return fmt.Sprintf("%#v", value)
}
