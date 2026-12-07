// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"bytes"
	"strings"
	"testing"
)

// Every credential shape the live log may carry is taken out, and what
// surrounds it stays. The values are synthetic redaction canaries.
func TestRedactLogLine_TakesOutCredentialShapes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ line, want string }{
		{"token glpat-ABCDEFGHIJKLMNOPQRSTUVWX", "token [REDACTED]"},                                    // gitleaks:allow
		{"push ghp_abcdefghijklmnopqrstuvwxyz0123 done", "push [REDACTED] done"},                        // gitleaks:allow
		{"x github_pat_ABCDEFGHIJKLMNOPQRSTUVWXYZ_123", "x [REDACTED]"},                                 // gitleaks:allow
		{"glpat-short stays", "glpat-short stays"},                                                      // gitleaks:allow
		{"Authorization: Bearer abc.def", "Authorization: Bearer [REDACTED]"},                           // gitleaks:allow
		{`authorization: basic dXNlcjpwYXNz", next`, `authorization: basic [REDACTED]", next`},          // gitleaks:allow
		{"PRIVATE-TOKEN: secretvalue", "PRIVATE-TOKEN: [REDACTED]"},                                     // gitleaks:allow
		{"Authorization: Bearer", "Authorization: [REDACTED]"},                                          // gitleaks:allow
		{"Set-Cookie: session=abc; Path=/", "Set-Cookie: [REDACTED]"},                                   // gitleaks:allow
		{"clone https://user:pass@forge.invalid/x.git", "clone https://[REDACTED]@forge.invalid/x.git"}, // gitleaks:allow
		{"login --password hunter2 --user me", "login --password [REDACTED] --user me"},                 // gitleaks:allow
		{"-token abc", "-token [REDACTED]"},                                                             // gitleaks:allow
		{`{"auth": "abc", "x": 1}`, `{"auth": "[REDACTED]", "x": 1}`},                                   // gitleaks:allow
		{"client_secret=abc,next", "client_secret=[REDACTED],next"},                                     // gitleaks:allow
		{"PASSWORD: 'abc'", "PASSWORD: '[REDACTED]'"},                                                   // gitleaks:allow
		{"token\x1b[0;m=inert-ansi-secret", "token=[REDACTED]"},                                         // gitleaks:allow
		{"\x1b[31mred\x1b[0m text", "red text"},
		{"oauth=keep is not auth", "oauth=keep is not auth"},
		{"--- PASS: TestFake (0.01s)", "--- PASS: TestFake (0.01s)"},
	} {
		if got := string(RedactLogLine([]byte(tc.line))); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.line, got, tc.want)
		}
	}
}

// The log is redacted a line at a time and keeps its line endings, a last
// line without one included.
func TestRedactLog_KeepsLinesAndEndings(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := RedactLog(&out, strings.NewReader("ok\ntoken=abc\n\nlast token=def")); err != nil {
		t.Fatal(err)
	}

	if want := "ok\ntoken=[REDACTED]\n\nlast token=[REDACTED]"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}
