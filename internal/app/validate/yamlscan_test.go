// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"slices"
	"strings"
	"testing"
)

func TestYAMLMappingScalarValues_IgnoresCommentsAndResolvesAliases(t *testing.T) {
	t.Parallel()

	sha := "1111111111111111111111111111111111111111"
	body := []byte(`# uses: example/ci/action@2222222222222222222222222222222222222222
x-step: &shared
  uses: example/ci/action@` + sha + `
jobs:
  build:
    steps:
      - *shared
`)

	values, err := yamlUsesValuesOf(body)
	if err != nil {
		t.Fatal(err)
	}

	if len(values) != 1 || pinnedSubjectSHA(values[0], "example/ci") != sha {
		t.Fatalf("uses values = %v", values)
	}
}

func TestYAMLScalarAliasBoundary_KeysAndValues(t *testing.T) {
	t.Parallel()

	body := []byte("x-value: &value example/ci/action@first\nx-key: &key uses\njobs:\n  build:\n    steps:\n      - uses: *value\n      - *key: example/ci/action@second\n")

	values, err := yamlUsesValuesOf(body)
	if err != nil || !slices.Equal(values, []string{"example/ci/action@first", "example/ci/action@second"}) {
		t.Fatalf("values=%v err=%v", values, err)
	}
}

// A sibling repository whose name extends the subject is a different
// repository: its pin must not be collected as the subject's. A value
// without a forge address starts with its repository; one with an address
// names it after the host.
func TestPinnedSubjectSHA_RequiresSubjectAsWholePathComponents(t *testing.T) {
	t.Parallel()

	sha := "1111111111111111111111111111111111111111"

	cases := map[string]struct {
		uses string
		want string
	}{
		"sibling repository extending the subject": {"example/ci-extras/.github/workflows/x.yml@" + sha, ""},
		"subject as a suffix of another owner":     {"myexample/ci/.github/workflows/x.yml@" + sha, ""},
		"plain forge shorthand":                    {"example/ci/.github/workflows/x.yml@" + sha, sha},
		"subject pinned directly":                  {"example/ci@" + sha, sha},
		"full URL form":                            {"https://forge.example/example/ci/.github/workflows/x.yml@" + sha, sha},
		"subject in another repository's path":     {"example/ci-extras/example/ci/x.yml@" + sha, ""},
		"subject under another owner":              {"prefix/example/ci/x.yml@" + sha, ""},
		"subject as a directory of itself":         {"example/ci/example/ci/x.yml@" + sha, sha},
		"URL form of a forge below a path":         {"https://forge.example/git/example/ci/x.yml@" + sha, sha},
		"URL form of a sibling repository":         {"https://forge.example/example/ci-extras/x.yml@" + sha, ""},
		"URL form with the owner as host suffix":   {"https://example/ci/x.yml@" + sha, ""},
		"branch ref is not a pin":                  {"example/ci/.github/workflows/x.yml@main", ""},
		// Forges name owners and repositories without regard to case.
		"owner in another case":                 {"Example/ci/.github/workflows/x.yml@" + sha, sha},
		"repository in another case":            {"example/CI/.github/workflows/x.yml@" + sha, sha},
		"URL form in another case":              {"https://forge.example/EXAMPLE/Ci/x.yml@" + sha, sha},
		"sibling repository in another case":    {"Example/CI-extras/x.yml@" + sha, ""},
		"subject under another owner, any case": {"prefix/Example/CI/x.yml@" + sha, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := pinnedSubjectSHA(tc.uses, "example/ci"); got != tc.want {
				t.Fatalf("pinnedSubjectSHA(%q) = %q, want %q", tc.uses, got, tc.want)
			}
		})
	}
}

// TestPinnedSubjectSHA_EnforcesTheCommitGrammar covers the pin grammar on its
// own, independently of where the subject sits in the value.
//
// The subject-component cases above all pin an all-ones SHA or the branch name
// "main", so they separate 40 characters from 4 and nothing else. Removing the
// hexadecimal check entirely leaves every one of them passing: the
// only property they need is length. That matters because the check is what
// distinguishes an immutable commit pin from a mutable ref, which is the whole
// point of requiring a pin — a 40-character tag or branch name is a legal Git
// ref, and treating one as a pin would report a mutable reference as immutable.
func TestPinnedSubjectSHA_EnforcesTheCommitGrammar(t *testing.T) {
	t.Parallel()

	const (
		hex40 = "0123456789abcdef0123456789abcdef01234567"
		hex39 = "0123456789abcdef0123456789abcdef0123456"
		hex41 = "0123456789abcdef0123456789abcdef012345678"
		hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)

	for name, tc := range map[string]struct {
		ref  string
		want string
		why  string
	}{
		"exactly 40 hexadecimal characters is a pin": {hex40, hex40, "the canonical Git object name"},
		"exactly 64 hexadecimal characters is a pin": {hex64, hex64, "the canonical SHA-256 Git object name"},
		"63 characters is not a pin":                 {hex64[:63], "", "an abbreviated SHA-256 object name is ambiguous"},
		"65 characters is not a pin":                 {hex64 + "a", "", "longer than either supported Git object format"},
		"64 characters with non-hex suffix":          {hex64[:63] + "g", "", "length does not prove a hexadecimal pin"},
		"uppercase SHA-256 is not a pin":             {strings.ToUpper(hex64), "", "pins are lowercase"},
		"39 characters is not a pin":                 {hex39, "", "an abbreviated object name is ambiguous and must not be accepted"},
		"41 characters is not a pin":                 {hex41, "", "longer than any Git SHA-1"},
		"a non-hex character at the end":             {"0123456789abcdef0123456789abcdef0123456g", "", "'g' is outside the hexadecimal alphabet"},
		"a non-hex character at the start":           {"z123456789abcdef0123456789abcdef01234567", "", "the first byte is checked like every other"},
		// Git renders object names in lowercase and every forge writes pins
		// that way, so uppercase is refused rather than normalised. Refusing
		// is the safe direction: the caller is told the ref is not a pin and
		// fails closed, where accepting would mean this validator and the
		// forge disagreeing about what the value is.
		"uppercase hexadecimal is not a pin": {"0123456789ABCDEF0123456789ABCDEF01234567", "", "pins are lowercase; refusing fails closed"},
		"a 40-character branch name is not a pin": {
			"release-branch-with-a-name-forty-chars-x", "",
			"length alone cannot decide this: a 40-character ref is legal and mutable",
		},
		"an empty ref is not a pin": {"", "", "uses: value ending in @ pins nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			uses := "example/ci/.github/workflows/x.yml@" + tc.ref
			if got := pinnedSubjectSHA(uses, "example/ci"); got != tc.want {
				t.Errorf("pinnedSubjectSHA(%q) = %q, want %q: %s", uses, got, tc.want, tc.why)
			}
		})
	}
}

// TestPinnedSubjectSHA_DegenerateSubjects covers the two subject values that
// have no pin to find, so the caller gets "" rather than a panic or a match
// against the wrong part of the value.
func TestPinnedSubjectSHA_DegenerateSubjects(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef01234567"

	for name, tc := range map[string]struct {
		uses, subject string
	}{
		"an empty subject matches nothing":       {"example/ci/x.yml@" + sha, ""},
		"the subject is the whole value, no ref": {"example/ci", "example/ci"},
		"the subject is absent from the value":   {"other/repo/x.yml@" + sha, "example/ci"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := pinnedSubjectSHA(tc.uses, tc.subject); got != "" {
				t.Errorf("pinnedSubjectSHA(%q, %q) = %q, want %q", tc.uses, tc.subject, got, "")
			}
		})
	}
}

// yamlUsesValuesOf keeps the value of every uses: key, for assertions that do
// not care about lines.
func yamlUsesValuesOf(data []byte) ([]string, error) {
	refs, err := yamlUsesRefs(data)
	if err != nil {
		return nil, err
	}

	values := make([]string, 0, len(refs))
	for _, ref := range refs {
		values = append(values, ref.value)
	}

	return values, nil
}
