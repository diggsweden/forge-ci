// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

var validForgeUsername = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ForgeKeysFetcher retrieves the raw authorized-keys body served at
// <serverURL>/<username>.keys (GitHub, GitLab, and Forgejo all expose this).
type ForgeKeysFetcher interface {
	FetchUserSSHKeys(ctx context.Context, serverURL, username string) ([]byte, error)
}

// SSHSigningKeyInput drives SSHSigningKey.
type SSHSigningKeyInput struct {
	PrivateKey string
	Username   string
	ServerURL  string
	SecretName string
}

const defaultSSHSigningKeyEnv = "SSH_SIGNING_KEY"

// SSHSigningKey validates an unencrypted OpenSSH private key in memory
// (never writing key material to disk or emitting private-key diagnostics) and
// verifies its SHA-256 fingerprint matches a public key registered for Username
// on ServerURL.
func SSHSigningKey(ctx context.Context, fetcher ForgeKeysFetcher, out io.Writer, in SSHSigningKeyInput) (string, error) {
	if fetcher == nil {
		return "", fmt.Errorf("validate ssh-signing-key: keys fetcher is required: %w", errs.ErrUsage)
	}

	secretName := in.SecretName
	if secretName == "" {
		secretName = defaultSSHSigningKeyEnv
	}

	if !validForgeUsername.MatchString(in.Username) {
		return "", fmt.Errorf("validate ssh-signing-key: invalid forge username %q: %w", in.Username, errs.ErrUsage)
	}

	origin, err := canonicalHTTPSOrigin(in.ServerURL)
	if err != nil {
		return "", fmt.Errorf("validate ssh-signing-key: %w", err)
	}

	if strings.TrimSpace(in.PrivateKey) == "" {
		return "", errs.CredentialRequired(errs.Credential{What: "SSH signing private key", Env: secretName})
	}

	fp, err := deriveOpenSSHFingerprint(in.PrivateKey, secretName)
	if err != nil {
		return "", err
	}

	if out != nil {
		_, _ = fmt.Fprintf(out, "OK: derived local public-key fingerprint: %s\n", fp)
	}

	body, err := fetcher.FetchUserSSHKeys(ctx, origin, in.Username)
	if err != nil {
		return "", fmt.Errorf("validate ssh-signing-key: fetch keys for %s from %s: %w", in.Username, origin, err)
	}

	if len(bytes.TrimSpace(body)) == 0 {
		return "", fmt.Errorf("validate ssh-signing-key: no SSH keys registered on %s for %s: %w", origin, in.Username, errs.ErrValidation)
	}

	if !authorizedKeysMatchFingerprint(body, fp) {
		return "", fmt.Errorf("validate ssh-signing-key: local key fingerprint %s does not match any key registered on %s for %s: %w", fp, origin, in.Username, errs.ErrValidation)
	}

	if out != nil {
		_, _ = fmt.Fprintf(out, "OK: key fingerprint matches registered key for %s on %s\n", in.Username, origin)
	}

	return fp, nil
}

func authorizedKeysMatchFingerprint(body []byte, fp string) bool {
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] == '#' {
			continue
		}

		pub, _, _, _, parseErr := ssh.ParseAuthorizedKey(line)
		if parseErr == nil && ssh.FingerprintSHA256(pub) == fp {
			return true
		}
	}

	return false
}

func deriveOpenSSHFingerprint(raw, secretName string) (string, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return "", fmt.Errorf("validate ssh-signing-key: %s must use an OpenSSH private-key envelope: %w", secretName, errs.ErrMalformedInput)
	}

	if block.Type == "ENCRYPTED PRIVATE KEY" ||
		strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED") ||
		block.Headers["DEK-Info"] != "" {
		return "", fmt.Errorf("validate ssh-signing-key: %s requires a passphrase; supply an unencrypted OpenSSH key for headless signing: %w", secretName, errs.ErrValidation)
	}

	if block.Type != "OPENSSH PRIVATE KEY" {
		return "", fmt.Errorf("validate ssh-signing-key: %s must use an OpenSSH private-key envelope: %w", secretName, errs.ErrMalformedInput)
	}

	signer, err := ssh.ParsePrivateKey([]byte(raw))
	if err != nil {
		if _, ok := errors.AsType[*ssh.PassphraseMissingError](err); ok {
			return "", fmt.Errorf("validate ssh-signing-key: %s requires a passphrase; supply an unencrypted OpenSSH key for headless signing: %w", secretName, errs.ErrValidation)
		}

		// Deliberately omit raw parser detail so no key material leaks.
		return "", fmt.Errorf("validate ssh-signing-key: %s could not be parsed as a valid OpenSSH private key: %w", secretName, errs.ErrMalformedInput)
	}

	return ssh.FingerprintSHA256(signer.PublicKey()), nil
}

func canonicalHTTPSOrigin(raw string) (string, error) {
	trimmed := strings.TrimRight(raw, "/")

	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("server-url must be a canonical HTTPS origin (got %q): %w", raw, errs.ErrUsage)
	}

	return trimmed, nil
}
