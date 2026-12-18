// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/google/go-github/v91/github"
)

// UploadSARIF runs only the local CLI, outside the scratch checkout. Pass the
// credential on stdin and never forward raw diagnostics to the test log.
func (d *GitHubDriver) UploadSARIF(ctx context.Context, repo Repo, private bool, binary, report, head, ref, category string, denied bool) error {
	if err := d.checkGitHubTarget(ctx, repo, ref, private); err != nil {
		return err
	}
	token := d.doc.Token
	if denied {
		token = "invalid-" + rand.Text()
	}
	// #nosec G204 -- built from the operator's frozen source, never the fixture.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, binary, "security", "upload-sarif", "--provider", "github", "--repository", repo.Owner+"/"+repo.Name,
		"--commit", head, "--ref", ref, "--category", category, "--sarif-file", report, "--token-file", "-")
	cmd.Env = []string{githubNoColor}
	cmd.Stdin = strings.NewReader(token)
	out, err := cmd.CombinedOutput()
	defer clear(out)
	if bytes.Contains(out, []byte(token)) {
		return fmt.Errorf("credential in upload diagnostics: %w", ErrVerification)
	}
	if !denied {
		return err
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 77 || !bytes.Contains(out, []byte("SARIF upload failed")) {
		return fmt.Errorf("expected upload permission denial: %w", ErrVerification)
	}

	return nil
}

// ReleaseAnalyses does not wait for alerts: clean container scans have none.
func (d *GitHubDriver) ReleaseAnalyses(ctx context.Context, repo Repo, ref string) ([]*github.ScanningAnalysis, error) {
	analyses, response, err := d.client.API().CodeScanning.ListAnalysesForRepo(ctx, repo.Owner, repo.Name, &github.AnalysesListOptions{Ref: &ref})
	if err != nil {
		return nil, err
	}
	if response.NextPage != 0 {
		return nil, ErrVerification
	}

	return analyses, nil
}

// SARIFInventory waits for asynchronous ingestion, retaining every category
// on the ref so a second upload cannot disappear behind a tool filter.
func (d *GitHubDriver) SARIFInventory(ctx context.Context, repo Repo, ref string) ([]*github.ScanningAnalysis, []*github.Alert, error) {
	return sarifInventory(ctx, d.client.API().CodeScanning, repo, ref)
}

func sarifInventory(ctx context.Context, scanning *github.CodeScanningService, repo Repo, ref string) ([]*github.ScanningAnalysis, []*github.Alert, error) {
	for {
		analyses, alerts, err := readSARIF(ctx, scanning, repo, ref)
		if err != nil || len(alerts) > 0 {
			return analyses, alerts, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func readSARIF(ctx context.Context, scanning *github.CodeScanningService, repo Repo, ref string) ([]*github.ScanningAnalysis, []*github.Alert, error) {
	analyses, page, err := scanning.ListAnalysesForRepo(ctx, repo.Owner, repo.Name, &github.AnalysesListOptions{Ref: &ref})
	if err != nil {
		if page != nil && page.StatusCode == http.StatusNotFound {
			return nil, nil, nil
		}

		return nil, nil, err
	}
	if incompleteSARIFPage(page) {
		return nil, nil, fmt.Errorf("incomplete analysis inventory: %w", ErrVerification)
	}
	if len(analyses) == 0 {
		return nil, nil, nil
	}
	alerts, page, err := scanning.ListAlertsForRepo(ctx, repo.Owner, repo.Name, &github.AlertListOptions{State: githubOpen, Ref: ref})
	if err == nil && incompleteSARIFPage(page) {
		return nil, nil, fmt.Errorf("incomplete alert inventory: %w", ErrVerification)
	}

	return analyses, alerts, err
}

func incompleteSARIFPage(r *github.Response) bool {
	return r == nil || r.NextPage != 0 || r.NextPageToken != "" || r.After != "" || r.Cursor != ""
}
