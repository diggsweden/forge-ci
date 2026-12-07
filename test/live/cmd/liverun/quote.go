// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// shellQuote quotes value as bash's printf %q does in a UTF-8 locale, the
// form the run log's header has always had: '' for nothing, ANSI-C $'...'
// for a value with a character that does not print, and otherwise each
// character the shell would read specially behind a backslash.
func shellQuote(value string) string {
	if value == "" {
		return "''"
	}

	if strings.ContainsFunc(value, func(r rune) bool { return r == utf8.RuneError || !unicode.IsPrint(r) && r != ' ' }) {
		return ansiQuote(value)
	}

	var quoted strings.Builder

	for i, r := range value {
		switch {
		case strings.ContainsRune(" \t\n'\"\\|&;()<>!{}*[?]^$`,", r),
			r == '~' && (i == 0 || value[i-1] == '=' || value[i-1] == ':'),
			r == '#' && i == 0:
			quoted.WriteByte('\\')
		}

		quoted.WriteRune(r)
	}

	return quoted.String()
}

// ansiQuote is bash's $'...' form of value.
func ansiQuote(value string) string {
	var quoted strings.Builder

	quoted.WriteString("$'")

	for len(value) > 0 {
		r, size := utf8.DecodeRuneInString(value)

		switch escape := map[rune]string{'\a': `\a`, '\b': `\b`, '\x1b': `\E`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`, '\v': `\v`, '\\': `\\`, '\'': `\'`}[r]; {
		case r == utf8.RuneError && size <= 1 || escape == "" && !unicode.IsPrint(r) && r != ' ':
			for _, b := range []byte(value[:size]) {
				_, _ = fmt.Fprintf(&quoted, `\%03o`, b)
			}
		case escape != "":
			quoted.WriteString(escape)
		default:
			quoted.WriteRune(r)
		}

		value = value[size:]
	}

	quoted.WriteString("'")

	return quoted.String()
}
