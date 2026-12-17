// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package maven

import (
	"bytes"
	"regexp"
	"strings"
	"time"
)

// defaultRetryAttempts, defaultRetryDelay, and defaultRetryMaxWait bound the
// outer exponential-backoff retries when a non-deploy Maven invocation fails on
// a transient repository or network error (waits of 5s, 10s).
const (
	defaultRetryAttempts = 3
	defaultRetryDelay    = 5 * time.Second
	defaultRetryMaxWait  = 30 * time.Second
)

const retryHandlerCountProperty = "aether.connector.http.retryHandler.count"

type mavenProperty struct {
	key   string
	value string
}

// defaultTransportProperties tune Maven Resolver's native HTTP transport for
// Maven Central 429/5xx resilience while throttling parallel downloads to
// reduce burst pressure.
var defaultTransportProperties = []mavenProperty{
	{key: retryHandlerCountProperty, value: "5"},
	{key: "aether.connector.http.retryHandler.interval", value: "2000"},
	{key: "aether.connector.http.retryHandler.intervalMax", value: "30000"},
	{key: "aether.connector.http.retryHandler.serviceUnavailable", value: "429,500,502,503,504"},
	{key: "aether.connector.basic.threads", value: "3"},
}

const (
	mavenDefineFlag  = "--define"
	mavenDeployPhase = "deploy"
)

// mavenValueFlags are Maven CLI flags that consume the next argv token as
// their value when not joined with "=". Tracking them prevents a flag value
// like `-f deploy` from being mistaken for a deploy lifecycle phase.
var mavenValueFlags = map[string]bool{
	"-b": true, "--builder": true,
	"-D": true, mavenDefineFlag: true,
	"-f": true, "--file": true,
	"-gs": true, "--global-settings": true,
	"-gt": true, "--global-toolchains": true,
	"-l": true, "--log-file": true,
	"-P": true, "--activate-profiles": true,
	"-pl": true, "--projects": true,
	"-rf": true, "--resume-from": true,
	"-s": true, "--settings": true,
	"-T": true, "--threads": true,
	"-t": true, "--toolchains": true,
}

// transientMavenPattern matches clearly transient Maven Central HTTP 429/5xx
// and network transport failures while avoiding permanent 4xx, compilation,
// test, or POM validation errors.
var transientMavenPattern = regexp.MustCompile(
	`(?i)\b(?:status\s+code|http\s+status)\s*:\s*(?:429|502|503|504)\b` +
		`|(?i)\b(?:too many requests|service unavailable|bad gateway|gateway timeout)\b` +
		`|(?i)\b(?:connection reset|read timed out|connect timed out)\b`,
)

// isDeployInvocation reports whether args invoke any Maven deploy phase or
// deploy plugin goal. Deployments are non-idempotent and must never receive
// injected transport retries or outer retries.
func isDeployInvocation(args []string) bool {
	skipNext := false

	for _, arg := range args {
		if skipNext {
			skipNext = false

			continue
		}

		if mavenValueFlags[arg] {
			skipNext = true

			continue
		}

		if strings.HasPrefix(arg, "-") {
			continue
		}

		goal, _, _ := strings.Cut(arg, "@")
		if goal == mavenDeployPhase || goal == "site-deploy" {
			return true
		}

		if strings.Contains(goal, ":") {
			parts := strings.Split(goal, ":")
			last := parts[len(parts)-1]

			if parts[0] == mavenDeployPhase || last == mavenDeployPhase || last == "deploy-file" {
				return true
			}
		}
	}

	return false
}

// definedMavenProperties extracts `-Dkey[=val]` and `--define[=]key[=val]`
// properties already supplied in args.
func definedMavenProperties(args []string) map[string]string {
	defined := make(map[string]string)

	for i := 0; i < len(args); i++ {
		arg := args[i]

		var prop string

		switch {
		case arg == "-D" || arg == "--define":
			if i+1 < len(args) {
				i++
				prop = args[i]
			}
		case strings.HasPrefix(arg, "-D"):
			prop = strings.TrimPrefix(arg, "-D")
		case strings.HasPrefix(arg, "--define="):
			prop = strings.TrimPrefix(arg, "--define=")
		default:
			continue
		}

		key, val, _ := strings.Cut(strings.TrimSpace(prop), "=")
		if key != "" {
			defined[key] = val
		}
	}

	return defined
}

// withTransportResilience appends default Maven Resolver HTTP retry and
// concurrency properties for non-deploy invocations when not already set by
// the caller. Deploy invocations and invocations that explicitly configure
// aether.connector.http.retryHandler.count are returned unchanged.
func withTransportResilience(args []string) []string {
	if isDeployInvocation(args) {
		return args
	}

	defined := definedMavenProperties(args)
	if _, explicit := defined[retryHandlerCountProperty]; explicit {
		return args
	}

	out := make([]string, 0, len(args)+len(defaultTransportProperties))
	out = append(out, args...)

	for _, prop := range defaultTransportProperties {
		if _, exists := defined[prop.key]; exists {
			continue
		}

		out = append(out, "-D"+prop.key+"="+prop.value)
	}

	return out
}

// shouldRetryInvocation reports whether an invocation is eligible for outer
// retries on transient Maven Central/network failures.
func shouldRetryInvocation(args []string) bool {
	if isDeployInvocation(args) {
		return false
	}

	defined := definedMavenProperties(args)
	if val, ok := defined[retryHandlerCountProperty]; ok && val == "0" {
		return false
	}

	return true
}

// isTransientMavenError reports whether captured Maven stdout/stderr indicates
// a clearly transient HTTP 429/5xx or network error rather than a compilation,
// test, validation, or permanent HTTP 4xx failure.
func isTransientMavenError(stdout, stderr []byte) bool {
	if at := bytes.LastIndex(stdout, []byte("] BUILD FAILURE")); at >= 0 {
		tail := stdout[at:]
		if bytes.Contains(tail, []byte("There are test failures.")) || bytes.Contains(stdout, []byte("[ERROR] COMPILATION ERROR")) {
			return false
		}
	}

	return transientMavenPattern.Match(stdout) || transientMavenPattern.Match(stderr)
}
