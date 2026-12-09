// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package ci

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Execute the shipped canonical receiver with retained earlier-attempt
// receipts, verifying that native metadata and byte verification still hold
// across failed-job-only reruns while refusing foreign, future, or forged
// producer attempts.
func TestCanonicalRetryProposal_OriginalAttemptStillBindsImmutableReceipt(t *testing.T) {
	script, err := filepath.Abs("canonical-cli-delivery.sh")
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		mutate   func(*canonicalFixture, map[string]any)
		accepted bool
	}{
		{name: "original successful producer receipt", accepted: true},
		{name: "current attempt receipt", accepted: true, mutate: func(f *canonicalFixture, m map[string]any) {
			f.env["PRODUCER_RUN_ATTEMPT"] = "2"
			f.env["PRODUCER_ARTIFACT_NAME"] = "forge-ci-canonical-linux-100-2-" + f.env["ENGINE_COMMIT"]
			m["name"] = f.env["PRODUCER_ARTIFACT_NAME"]
		}},
		{name: "earlier other run", mutate: func(_ *canonicalFixture, m map[string]any) { m["workflow_run"].(map[string]any)["id"] = 99 }},
		{name: "earlier other source", mutate: func(_ *canonicalFixture, m map[string]any) {
			m["workflow_run"].(map[string]any)["head_sha"] = strings.Repeat("c", 40)
		}},
		{name: "other repository", mutate: func(_ *canonicalFixture, m map[string]any) { m["workflow_run"].(map[string]any)["repository_id"] = 201 }},
		{name: "substituted artifact id", mutate: func(_ *canonicalFixture, m map[string]any) { m["id"] = 301 }},
		{name: "substituted artifact name", mutate: func(_ *canonicalFixture, m map[string]any) { m["name"] = "forge-ci-canonical-linux-100-2-foreign" }},
		{name: "expired original", mutate: func(_ *canonicalFixture, m map[string]any) { m["expired"] = true }},
		{name: "tampered original bytes", mutate: func(f *canonicalFixture, _ map[string]any) { f.cli += "\n# changed bytes\n" }},
		{name: "foreign engine", mutate: func(f *canonicalFixture, _ map[string]any) { f.env["PRODUCER_ENGINE_COMMIT"] = strings.Repeat("d", 40) }},
		{name: "future attempt", mutate: func(f *canonicalFixture, _ map[string]any) { f.env["PRODUCER_RUN_ATTEMPT"] = "3" }},
		{name: "zero attempt", mutate: func(f *canonicalFixture, _ map[string]any) { f.env["PRODUCER_RUN_ATTEMPT"] = "0" }},
		{name: "overflow attempt", mutate: func(f *canonicalFixture, _ map[string]any) { f.env["PRODUCER_RUN_ATTEMPT"] = "18446744073709551617" }},
		{name: "arithmetic injection", mutate: func(f *canonicalFixture, _ map[string]any) { f.env["PRODUCER_RUN_ATTEMPT"] = "x[$(touch unexpected)]" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newCanonicalFixture(t)
			fixture.env["PRODUCER_RUN_ATTEMPT"] = "1"
			fixture.env["PRODUCER_ARTIFACT_NAME"] = "forge-ci-canonical-linux-100-1-" + fixture.env["ENGINE_COMMIT"]
			fixture.writeMetadata(t, func(m map[string]any) {
				m["name"] = fixture.env["PRODUCER_ARTIFACT_NAME"]
				if tc.mutate != nil {
					tc.mutate(fixture, m)
				}
			})

			call := func(mode string) ([]byte, error) {
				cmd := exec.CommandContext(t.Context(), "/bin/bash", "--noprofile", "--norc", script, mode)

				cmd.Dir = fixture.root
				for key, value := range fixture.env {
					cmd.Env = append(cmd.Env, key+"="+value)
				}

				return cmd.CombinedOutput()
			}

			out, err := call("prepare")
			if err == nil {
				out, err = call("admit")
			}

			if err == nil {
				canonicalWrite(t, fixture.binary, fixture.cli, 0o600)
				canonicalWrite(t, fixture.other, fixture.cli, 0o600)

				out, err = call("receive")
			}

			if tc.accepted {
				require.NoError(t, err, string(out))
				require.FileExists(t, fixture.marker)
			} else {
				require.Error(t, err, string(out))
				require.NoFileExists(t, fixture.marker)
				require.NoFileExists(t, fixture.helperMarker)
			}

			require.NoFileExists(t, filepath.Join(fixture.root, "unexpected"))
			require.NoFileExists(t, fixture.gitMarker)
		})
	}
}
