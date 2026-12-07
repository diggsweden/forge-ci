// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
)

// redacted replaces what RedactLogLine takes out of a line.
const redacted = "[REDACTED]"

// logShapes are the credential shapes a live run's log is redacted of. The
// log is written before any scenario runs, so it cannot know the values the
// scenarios handle (secrettext.Redact takes those); it takes out what looks
// like one: forge token prefixes, credential headers, URL userinfo,
// credential flags and credential-named keys. Each pattern matches leftmost
// longest, as the POSIX tools that used to redact the log did, and replaces
// the match by its replacement, $1 being what precedes the value.
var logShapes = []struct {
	pattern     *regexp.Regexp
	replacement []byte
}{
	// A terminal escape sequence first, so a colored separator cannot hide
	// a key from the patterns after it.
	{longest(`\x1b\[[0-?]*[ -/]*[@-~]`), nil},
	{longest(`(gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,})`), []byte(redacted)},
	{longest(`(?i)((Authorization|Proxy-Authorization|PRIVATE-TOKEN|JOB-TOKEN|X-Registry-Auth):[[:space:]]*((Basic|Bearer|token)[[:space:]]*)?)[^[:space:]"]+`), []byte("${1}" + redacted)},
	{longest(`(?i)((Set-)?Cookie:[[:space:]]*).*`), []byte("${1}" + redacted)},
	{longest(`(://)[^/@[:space:]]+@`), []byte("${1}" + redacted + "@")},
	{longest(`(?i)(--?(password|passwd|token|secret)[[:space:]]+)[^[:space:]]+`), []byte("${1}" + redacted)},
	{longest(`(?i)((\bauth|token|password|passwd|secret|client_secret)["']?[[:space:]]*[:=][[:space:]]*["']?)[^,"'[:space:]}]+`), []byte("${1}" + redacted)},
}

func longest(pattern string) *regexp.Regexp {
	compiled := regexp.MustCompile(pattern)
	compiled.Longest()

	return compiled
}

// RedactLogLine takes the credential shapes of logShapes out of one line
// of a live run's log, without its line ending.
func RedactLogLine(line []byte) []byte {
	for _, shape := range logShapes {
		line = shape.pattern.ReplaceAll(line, shape.replacement)
	}

	return line
}

// RedactLog copies in to out a line at a time, each line redacted
// (RedactLogLine) and written as soon as it ends, so a reader of out sees
// a run's progress. A last line without an ending is written without one.
func RedactLog(out io.Writer, in io.Reader) error {
	reader := bufio.NewReader(in)

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			body, ending := bytes.CutSuffix(line, []byte("\n"))

			redactedLine := RedactLogLine(body)
			if ending {
				redactedLine = append(redactedLine, '\n')
			}

			if _, writeErr := out.Write(redactedLine); writeErr != nil {
				return writeErr
			}
		}

		if err == io.EOF {
			return nil
		}

		if err != nil {
			return err
		}
	}
}
