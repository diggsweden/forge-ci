// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package forgejo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/diggsweden/forge-ci/internal/adapters/httpretry"
	domainartifact "github.com/diggsweden/forge-ci/internal/domain/artifact"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

const (
	forgejoArtifactPageLimit = 50
	maxForgejoArtifactPages  = 100
)

type forgejoActionArtifact struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Expired bool   `json:"expired"`
}

// DeleteRunArtifact removes every non-expired artifact of one workflow run
// whose name matches in.Name exactly, using Forgejo's REST Actions artifacts
// endpoints:
//
//	GET    /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/artifacts?name=<name>
//	DELETE /api/v1/repos/{owner}/{repo}/actions/artifacts/{artifact_id}
//
// Deletion is idempotent: an already-deleted artifact (404 on DELETE) does not
// fail the call, and IgnoreMissing treats zero matches as success.
func (p *Provider) DeleteRunArtifact(ctx context.Context, in provider.RunArtifactDelete) (int, error) {
	if err := domainartifact.ValidateName(in.Name); err != nil {
		return 0, err
	}

	server, err := p.serverURL()
	if err != nil {
		return 0, err
	}

	owner, repo, err := splitRepo(cmp.Or(in.Repository, p.repository()))
	if err != nil {
		return 0, fmt.Errorf("forgejo delete run artifact %q: %w", in.Name, err)
	}

	runIDStr := strings.TrimSpace(cmp.Or(in.RunID, runcontext.RunID().Resolve(p.envFunc())))
	if runIDStr == "" {
		return 0, fmt.Errorf("forgejo delete run artifact %q: run-id is required: %w", in.Name, errs.ErrUsage)
	}

	runID, err := strconv.ParseInt(runIDStr, 10, 64)
	if err != nil || runID <= 0 {
		return 0, fmt.Errorf("forgejo delete run artifact %q: invalid run-id %q: %w", in.Name, runIDStr, errs.ErrUsage)
	}

	token := p.credential().For(server)
	if token == "" {
		return 0, fmt.Errorf("forgejo delete run artifact %q: API token is required: %w", in.Name, errs.ErrPrerequisite)
	}

	httpClient := httpretry.SameAuthority(p.httpClient(), "Forgejo")

	ids, err := listForgejoRunArtifactIDs(ctx, httpClient, server, token, owner, repo, runID, in.Name)
	if err != nil {
		return 0, fmt.Errorf("forgejo delete run artifact %q: %w", in.Name, err)
	}

	if len(ids) == 0 {
		if in.IgnoreMissing {
			return 0, nil
		}

		return 0, fmt.Errorf("forgejo delete run artifact %q in run %d: %w", in.Name, runID, errs.ErrMissingInput)
	}

	deleted := 0

	for _, id := range ids {
		ok, err := deleteForgejoArtifactByID(ctx, httpClient, server, token, owner, repo, id)
		if err != nil {
			return deleted, fmt.Errorf("forgejo delete run artifact %q (id %d): %w", in.Name, id, err)
		}

		if ok {
			deleted++
		}
	}

	return deleted, nil
}

func listForgejoRunArtifactIDs(ctx context.Context, client *http.Client, server, token, owner, repo string, runID int64, name string) ([]int64, error) {
	var ids []int64

	for page := 1; page <= maxForgejoArtifactPages; page++ {
		endpoint := fmt.Sprintf("%s/api/v1/repos/%s/%s/actions/runs/%d/artifacts?name=%s&page=%d&limit=%d",
			server, url.PathEscape(owner), url.PathEscape(repo), runID, url.QueryEscape(name), page, forgejoArtifactPageLimit)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
		if err != nil {
			return nil, err
		}

		req.Header.Set("Authorization", "token "+token)
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("list run artifacts: %w: %w", err, errs.RequestFailure(err))
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRuntimeJSONBytes+1))
		_ = resp.Body.Close()

		if readErr != nil {
			return nil, fmt.Errorf("read run artifacts response: %w", readErr)
		}

		if resp.StatusCode != http.StatusOK {
			return nil, classifyForgejoHTTPStatus(resp.StatusCode, "list run artifacts")
		}

		if int64(len(body)) > maxRuntimeJSONBytes {
			return nil, fmt.Errorf("run artifacts response exceeds %d bytes: %w", maxRuntimeJSONBytes, errs.ErrValidation)
		}

		items, err := decodeForgejoArtifactList(body)
		if err != nil {
			return nil, fmt.Errorf("decode run artifacts: %w", err)
		}

		for _, item := range items {
			if item.Name == name && !item.Expired && item.ID > 0 {
				ids = append(ids, item.ID)
			}
		}

		if len(items) < forgejoArtifactPageLimit {
			break
		}
	}

	return ids, nil
}

// decodeForgejoArtifactList accepts either a bare JSON array (Forgejo/Arbinel
// ActionArtifactList) or a GitHub-shaped {"artifacts": [...]} wrapper.
func decodeForgejoArtifactList(body []byte) ([]forgejoActionArtifact, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}

	if trimmed[0] == '[' {
		var items []forgejoActionArtifact
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}

		return items, nil
	}

	var wrapped struct {
		Artifacts []forgejoActionArtifact `json:"artifacts"`
	}

	if err := json.Unmarshal(trimmed, &wrapped); err != nil {
		return nil, err
	}

	return wrapped.Artifacts, nil
}

func deleteForgejoArtifactByID(ctx context.Context, client *http.Client, server, token, owner, repo string, id int64) (bool, error) {
	endpoint := fmt.Sprintf("%s/api/v1/repos/%s/%s/actions/artifacts/%d",
		server, url.PathEscape(owner), url.PathEscape(repo), id)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, http.NoBody)
	if err != nil {
		return false, err
	}

	req.Header.Set("Authorization", "token "+token)

	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("delete artifact: %w: %w", err, errs.RequestFailure(err))
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, classifyForgejoHTTPStatus(resp.StatusCode, "delete artifact")
	}
}

func classifyForgejoHTTPStatus(code int, action string) error {
	cls := errs.ErrValidation
	if mapped := errs.FromHTTPStatus(code); mapped != nil {
		cls = mapped
	}

	return fmt.Errorf("%s: HTTP %d: %w", action, code, cls)
}
