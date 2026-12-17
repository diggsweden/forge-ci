// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"net/url"
	"strings"

	"codefloe.com/itiquette/forge-lab-contract/packagepublish"
)

// ConfigurePackagePublisher returns the injected value only for checking
// job logs for disclosures. Never log it or execute receipt commands.
func (d *ForgejoDriver) ConfigurePackagePublisher(ctx context.Context, repo Repo, path, secret string) (string, error) {
	api, err := url.Parse(d.endpoint.APIBaseURL)
	if err != nil || api.Scheme != "https" || repo.Owner != d.endpoint.Owner() || repo.ID <= 0 ||
		!strings.HasPrefix(repo.Name, d.session.RunPrefix()) {
		return "", ErrVerification
	}
	token, err := packagepublish.Load(path, api.Host, repo.Owner)
	if err != nil {
		return "", err
	}
	defer clear(token)

	return d.setPublisher(ctx, repo, secret, string(token))
}

func (d *ForgejoDriver) setPublisher(ctx context.Context, repo Repo, secret, token string) (string, error) {
	var current struct {
		ID int64 `json:"id"`
	}
	if err := labGetJSON(ctx, d.client, d.repoURL(repo), &current); err != nil || current.ID != repo.ID {
		return "", ErrVerification
	}
	if err := d.ConfigureAuth(ctx, repo, map[string]string{secret: token}, nil); err != nil {
		return "", err
	}

	return token, nil
}
