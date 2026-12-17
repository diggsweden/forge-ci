// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

// Keep the authorized destination independent of the caller's mutable copy.
type privateAssetRead struct {
	client labHTTP
	target string
	asset  ReleaseAsset
}

func (r *privateAssetRead) download(ctx context.Context, asset ReleaseAsset, dir string) (string, error) {
	asset.private = nil
	if asset != r.asset {
		return "", fmt.Errorf("private release asset changed: %w", ErrVerification)
	}
	body, err := releaseGET(ctx, r.client, r.target)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()

	return saveAsset(body, asset, dir)
}

func (d *labDriver) checkReleaseLookup(repo Repo, tag string) error {
	if repo.ID <= 0 || !releaseSegment(repo.Name) || !validReleaseTag(tag) {
		return ErrVerification
	}
	for owner := range strings.SplitSeq(repo.Owner, "/") {
		if !releaseSegment(owner) {
			return ErrVerification
		}
	}
	if repo.Handle != nil {
		handle, err := d.repositoryHandle(repo)
		if err != nil || handle.Owner() != repo.Owner || handle.Name() != repo.Name {
			return fmt.Errorf("release repository mismatch: %w", ErrVerification)
		}
	}

	return nil
}

// The contract's repository handle binds identity but does not expose
// visibility. Only an acknowledged scratch project can grant private reads.
func (d *labDriver) privateRelease(ctx context.Context, repo Repo, project, tag, actual string) (bool, error) {
	if tag != actual {
		return false, fmt.Errorf("release tag mismatch: %w", ErrVerification)
	}
	if repo.Handle == nil {
		return false, nil
	}
	var meta formatMetadata
	if err := d.releaseJSON(ctx, project, &meta); err != nil {
		return false, err
	}

	return d.releaseVisibility(repo, meta)
}

const releasePublic = "public"

func (d *labDriver) releaseVisibility(repo Repo, meta formatMetadata) (bool, error) {
	slug := repo.Owner + "/" + repo.Name
	if meta.ID == repo.ID {
		if d.endpoint.Forge == labcontract.Forgejo && meta.FullName == slug && meta.Private != nil {
			return *meta.Private, nil
		}
		if d.endpoint.Forge == labcontract.GitLab && meta.Path == slug &&
			(meta.Visibility == releasePublic || meta.Visibility == visibilityPrivate) {
			return meta.Visibility == visibilityPrivate, nil
		}
	}

	return false, fmt.Errorf("release project identity or visibility mismatch: %w", ErrVerification)
}

func validReleaseTag(value string) bool {
	return value != "" && value != "." && value != ".."
}

func releaseSegment(value string) bool {
	return validReleaseTag(value) && !strings.ContainsAny(value, "/\\%?#\x00\r\n")
}

func (d *ForgejoDriver) bindForgejoAsset(repo Repo, tag string, releaseID, assetID int64, asset *ReleaseAsset) error {
	if releaseID <= 0 || assetID <= 0 || asset.Size <= 0 {
		return ErrVerification
	}
	// Forgejo's release attachment API returns metadata. The browser route
	// identifies the bytes by repository, tag and file name.
	target := strings.TrimRight(d.endpoint.WebBaseURL, "/") + "/" + repo.Owner + "/" + repo.Name +
		"/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(asset.Name)
	if !releaseSegment(tag) || !releaseSegment(asset.Name) || asset.DownloadURL != target {
		return fmt.Errorf("unexpected Forgejo release attachment: %w", ErrVerification)
	}
	asset.private = &privateAssetRead{client: d.client, target: target, asset: *asset}

	return nil
}

var gitLabUploadSecret = regexp.MustCompile(`^[0-9a-f]{32}$`)

// VerifyUploadRemoved checks the original public download, independently of
// the release's current links. A login redirect or permission error is not
// evidence of deletion. Never log the upload URL or forward authorization.
func (d *GitLabDriver) VerifyUploadRemoved(ctx context.Context, repo Repo, asset ReleaseAsset) error {
	if _, err := d.repositoryHandle(repo); err != nil {
		return err
	}
	if asset.private != nil || d.gitLabUploadPath(repo, asset) == "" {
		return ErrVerification
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, http.NoBody)
	if err != nil || req.URL.User != nil {
		return ErrVerification
	}
	client := *d.session.HTTP()
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot check removed upload: %w", ErrVerification)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("old GitLab upload returned HTTP %d: %w", resp.StatusCode, ErrVerification)
	}

	return nil
}

func (d *GitLabDriver) bindGitLabAsset(repo Repo, project string, asset *ReleaseAsset) error {
	path := d.gitLabUploadPath(repo, *asset)
	if path == "" {
		return fmt.Errorf("unexpected GitLab release upload: %w", ErrVerification)
	}
	asset.private = &privateAssetRead{client: d.client, target: project + path, asset: *asset}

	return nil
}

func (d *GitLabDriver) gitLabUploadPath(repo Repo, asset ReleaseAsset) string {
	web := strings.TrimRight(d.endpoint.WebBaseURL, "/")
	paths := []string{web + "/" + repo.Owner + "/" + repo.Name, fmt.Sprintf("%s/-/project/%d", web, repo.ID)}
	for _, path := range paths {
		tail, ok := strings.CutPrefix(asset.DownloadURL, path+"/uploads/")
		secret, filename, found := strings.Cut(tail, "/")
		if ok && found && gitLabUploadSecret.MatchString(secret) && releaseSegment(asset.Name) && filename == url.PathEscape(asset.Name) {
			return "/uploads/" + secret + "/" + filename
		}
	}

	return ""
}

func (d *labDriver) releaseJSON(ctx context.Context, endpoint string, out any) error {
	body, err := releaseGET(ctx, d.client, endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if err := json.NewDecoder(body).Decode(out); err != nil {
		return fmt.Errorf("invalid release metadata: %w", ErrVerification)
	}

	return nil
}

// Never expose upload secrets in URLs, redirect locations or response bodies.
func releaseGET(ctx context.Context, provider labHTTP, endpoint string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil || req.URL.User != nil || req.URL.Host == "" || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return nil, fmt.Errorf("invalid release endpoint: %w", ErrVerification)
	}
	client := *provider.HTTP()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	provider.Authorize(req)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return nil, fmt.Errorf("release request failed: %w", ErrVerification)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("release request HTTP 404: %w: %w", ErrHTTPStatus, errNotFound)
	}

	return nil, fmt.Errorf("release request HTTP %d: %w", resp.StatusCode, ErrHTTPStatus)
}
