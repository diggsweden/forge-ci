// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"testing"

	"golang.org/x/crypto/ssh"

	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

type stubKeysFetcher struct {
	body []byte
	err  error
}

func (s stubKeysFetcher) FetchUserSSHKeys(_ context.Context, _, _ string) ([]byte, error) {
	return s.body, s.err
}

func testOpenSSHKeyPair(t *testing.T, passphrase string) (string, string) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test-bot")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test-bot", []byte(passphrase))
	}

	if err != nil {
		t.Fatal(err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}

	return string(pem.EncodeToMemory(block)), string(ssh.MarshalAuthorizedKey(sshPub))
}

func TestValidateSSHSigningKey_MatchesRegisteredKey(t *testing.T) {
	t.Parallel()

	priv, pub := testOpenSSHKeyPair(t, "")
	var out bytes.Buffer

	fp, err := appvalidate.ValidateSSHSigningKey(t.Context(), stubKeysFetcher{body: []byte(pub)}, &out, appvalidate.SSHSigningKeyInput{
		PrivateKey: priv,
		Username:   "release-bot",
		ServerURL:  "https://codefloe.com/",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fp == "" {
		t.Fatal("expected non-empty SHA256 fingerprint")
	}
}

func TestValidateSSHSigningKey_RefusesMismatchEncryptedAndBadInputs(t *testing.T) {
	t.Parallel()

	priv, _ := testOpenSSHKeyPair(t, "")
	_, otherPub := testOpenSSHKeyPair(t, "")
	encPriv, _ := testOpenSSHKeyPair(t, "secret-passphrase")

	tests := []struct {
		name    string
		in      appvalidate.SSHSigningKeyInput
		fetcher stubKeysFetcher
		wantErr error
	}{
		{
			name:    "mismatched registered key",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: priv, Username: "bot", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrValidation,
		},
		{
			name:    "no registered keys",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: priv, Username: "bot", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte("   \n")},
			wantErr: errs.ErrValidation,
		},
		{
			name:    "encrypted openssh key",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: encPriv, Username: "bot", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrValidation,
		},
		{
			name:    "missing key secret",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: "", Username: "bot", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrPermissionDenied,
		},
		{
			name:    "non-openssh envelope",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("dummy")})), Username: "bot", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrMalformedInput,
		},
		{
			name:    "non-https server url",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: priv, Username: "bot", ServerURL: "http://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrUsage,
		},
		{
			name:    "invalid username",
			in:      appvalidate.SSHSigningKeyInput{PrivateKey: priv, Username: "../evil", ServerURL: "https://codefloe.com"},
			fetcher: stubKeysFetcher{body: []byte(otherPub)},
			wantErr: errs.ErrUsage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := appvalidate.ValidateSSHSigningKey(t.Context(), tc.fetcher, nil, tc.in)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
