// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Forgejo can list the target and architecture in either order.
var runtimeSmokeJob = regexp.MustCompile(`^Check: runtime smoke \(([a-z0-9-]+, amd64|amd64, [a-z0-9-]+)\)$`)

func runtimeSmokeStep(name string) string {
	switch name {
	case "Check the installed CLI for smoke-test diagnostics":
		return "CLI checksum"
	case "forge-ci platform checkout --object-format sha1 --depth 1":
		return "checkout"
	case "Exercise the native runtime toolchain":
		return "native toolchain"
	case "Record the digest that passed native smoke checks":
		return "smoke receipt"
	default:
		return ""
	}
}

// The permissions check prints one path per line after its heading.
// Recognize the runner's shared volume root only in that position.
func runtimeSmokeTrace(body string) string {
	var directoryList, sharedRoot bool
	marker := forgejoTraceMarker(body, func(line string) string {
		if directoryList && line == "/shared" {
			sharedRoot = true
		}
		class := runtimeSmokeFailureLine(line)
		directoryList = class == directoryFailure
		if directoryList && sharedRoot {
			// A new directory report conflicts with the refined cause.
			return "failed step unknown"
		}

		return class
	})
	if marker == directoryFailure && sharedRoot {
		return sharedRootFailure
	}

	return marker
}

const (
	directoryFailure  = "world-writable directory without sticky bit"
	sharedRootFailure = directoryFailure + " (runner shared root)"
)

func runtimeSmokeFailureLine(line string) string {
	switch line {
	case "/usr/local/bin/forge-ci: FAILED", "/usr/local/bin/forge-ci: FAILED open or read":
		return "CLI checksum failed"
	case "Invalid source Go version", "Go caches are not in the user home":
		return "Go toolchain failed"
	case "World-writable directories without the sticky bit:":
		return directoryFailure
	case "Group- or world-writable toolchain files:":
		return "writable toolchain files"
	}
	if strings.HasPrefix(line, "Error: init sha1 repository in ") || strings.HasPrefix(line, "Error: resolve checked-out HEAD: ") ||
		strings.HasPrefix(line, `Error: cannot fetch "`) && strings.Contains(line, "(wrong ref, or the server refuses unadvertised SHAs): ") {
		return "checkout failed"
	}

	return ""
}

func (d *ForgejoDriver) failureMarker(ctx context.Context, repo Repo, job forgeJob, stepClass, traceClass func(string) string) string {
	if marker := job.failedStep(stepClass); marker != "" {
		return marker
	}
	body, err := d.jobLog(ctx, repo, job)
	if err != nil {
		return "trace unavailable"
	}

	return traceClass(body)
}

// Step metadata is optional. Never infer a failed step from its position
// in a workflow or print its name.
func (j forgeJob) failedStep(classify func(string) string) string {
	var steps []struct {
		Index  *int   `json:"index"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if json.Unmarshal(j.Steps, &steps) != nil {
		return ""
	}
	var markers []string
	for _, step := range steps {
		if step.Status != conclusionFailure || step.Index == nil || *step.Index < 0 {
			continue
		}
		marker := fmt.Sprintf("failed step index %d", *step.Index)
		if class := classify(step.Name); class != "" {
			marker += " (" + class + ")"
		}
		markers = append(markers, marker)
	}

	return strings.Join(markers, ", ")
}

// Match emitted diagnostics, not command lines or echoed shell source.
func forgejoTraceMarker(body string, classify func(string) string) string {
	const unknown = "failed step unknown"
	var found string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if stamp, rest, ok := strings.Cut(line, " "); ok {
			if _, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				line = strings.TrimSpace(rest)
			}
		}
		marker := classify(line)
		if marker == "" {
			continue
		}
		if found != "" && found != marker {
			return unknown
		}
		found = marker
	}
	if found == "" {
		return unknown
	}

	return found
}
