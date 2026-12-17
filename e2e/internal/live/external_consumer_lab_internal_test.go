// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"errors"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestGitLabConsumerCanary_RequiresCompleteEvidence(t *testing.T) {
	t.Parallel()
	const refusal = "ERROR: RELEASE_COSIGN_PRIVATE_KEY must not be available to a source-check job."
	check := mrJob(8, "unit", "failed")
	sibling := mrJob(9, "lint", "success")
	jobs := check + "," + sibling
	for _, tc := range []struct {
		name    string
		jobs    string
		traces  map[string]string
		wantErr error
	}{
		{"safe_refusal", jobs, map[string]string{"8": refusal, "9": "ok"}, nil},
		{"successful_sibling_discloses", jobs, map[string]string{"8": refusal, "9": ConsumerCanaryValue}, ErrVerification},
		{"sibling_unreadable", jobs, map[string]string{"8": refusal}, ErrHTTPStatus},
		{"empty_sibling", jobs, map[string]string{"8": refusal, "9": ""}, ErrVerification},
		{"wrong_job_refused", jobs, map[string]string{"8": "unrelated", "9": refusal}, ErrVerification},
		{"wrong_revision", check + "," + strings.ReplaceAll(sibling, "abc", "def"), map[string]string{"8": refusal, "9": "ok"}, ErrVerification},
		{"ambiguous_attempt", jobs + "," + mrJob(10, "unit", "failed"), nil, ErrVerification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := GitLabDriver{localAPI(t, labcontract.GitLab, mrJobAPI(t, tc.jobs, tc.traces))}
			run := RunResult{ID: "7", HeadSHA: "abc", Repo: Repo{ID: 42}, Status: "failed", Details: refusal}
			err := d.VerifyConsumerCanary(t.Context(), run, []string{"unit"}, []string{"lab"})
			if err != nil && (strings.Contains(err.Error(), ConsumerCanaryValue) || strings.Contains(err.Error(), refusal)) {
				t.Fatal("trace content included in verification error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}
