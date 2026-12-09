// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/urfave/cli/v3"

	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/secret"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const (
	maxSSHKeysBytes       = 1 << 20 // 1 MiB safety limit
	sshKeysRequestTimeout = 30 * time.Second
)

func sshSigningKeyCmd() *cli.Command {
	return &cli.Command{
		Name:  "ssh-signing-key",
		Usage: "verify an unencrypted OpenSSH signing key matches a key registered for a bot user on the forge",
		Description: `Parses the OpenSSH private key in memory (never writing key material to disk)
and verifies its SHA-256 fingerprint matches a public key served at
<server-url>/<username>.keys (works on GitHub, GitLab, and Forgejo).

EXAMPLE:
   SSH_SIGNING_KEY="$RELEASE_SSH_SIGNING_KEY" \
   forge-ci validate ssh-signing-key --username release-bot --server-url https://codefloe.com`,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "username",
				Required: true,
				Usage:    "forge username whose registered <server-url>/<username>.keys must contain this key",
			},
			&cli.StringFlag{
				Name:  "secret-env",
				Value: "SSH_SIGNING_KEY",
				Usage: "environment variable holding the unencrypted OpenSSH private key (default: SSH_SIGNING_KEY)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			secretEnv := cmd.String("secret-env")

			privateKey, err := secret.Resolve("", secretEnv)
			if err != nil {
				return err
			}

			_, err = appvalidate.ValidateSSHSigningKey(ctx, httpKeysFetcher{}, os.Stdout, appvalidate.SSHSigningKeyInput{
				PrivateKey: privateKey,
				Username:   cmd.String("username"),
				ServerURL:  cienv.ServerURLOf(cmd),
				SecretName: secretEnv,
			})

			return err
		},
	}
}

type httpKeysFetcher struct{}

func (httpKeysFetcher) FetchUserSSHKeys(ctx context.Context, serverURL, username string) ([]byte, error) {
	client := &http.Client{
		Timeout: sshKeysRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return fmt.Errorf("refusing non-HTTPS redirect: %w", errs.ErrValidation)
			}

			if len(via) >= 5 {
				return fmt.Errorf("too many redirects: %w", errs.ErrDependencyUnavailable)
			}

			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/"+username+".keys", nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w: %w", err, errs.ErrDependencyUnavailable)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("forge user %q not found (HTTP 404): %w", username, errs.ErrMissingInput)
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, fmt.Errorf("forge returned HTTP %d: %w", resp.StatusCode, errs.ErrDependencyUnavailable)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("forge returned HTTP %d: %w", resp.StatusCode, errs.ErrValidation)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSSHKeysBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w: %w", err, errs.ErrDependencyUnavailable)
	}

	if len(body) > maxSSHKeysBytes {
		return nil, fmt.Errorf("keys response exceeded 1 MiB safety limit: %w", errs.ErrValidation)
	}

	return body, nil
}
