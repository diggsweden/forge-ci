// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// SSHSigner holds an ephemeral Ed25519 keypair used to sign release-request
// tags and populate .forge-ci/allowed_signers in scratch repositories.
type SSHSigner struct {
	Principal      string
	PrivateKeyPEM  string
	PublicKeyLine  string
	Fingerprint    string
	AllowedSigners string
}

// GenerateSSHSigner generates a fresh ephemeral Ed25519 SSH signing keypair
// for principal (e.g. "forge-ci-e2e@example.invalid").
func GenerateSSHSigner(principal string) (*SSHSigner, error) {
	if strings.TrimSpace(principal) == "" {
		principal = "forge-ci-e2e@example.invalid"
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("encode ssh public key: %w", err)
	}

	pemBlock, err := ssh.MarshalPrivateKey(priv, "forge-ci-e2e")
	if err != nil {
		return nil, fmt.Errorf("marshal openssh private key: %w", err)
	}

	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))

	return &SSHSigner{
		Principal:      principal,
		PrivateKeyPEM:  string(pem.EncodeToMemory(pemBlock)),
		PublicKeyLine:  pubLine,
		Fingerprint:    ssh.FingerprintSHA256(sshPub),
		AllowedSigners: fmt.Sprintf("%s namespaces=\"git\" %s\n", principal, pubLine),
	}, nil
}
