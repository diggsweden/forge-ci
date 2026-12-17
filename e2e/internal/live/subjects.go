// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

// VerifySubjects binds the two independently signed statements to the bytes
// a consumer actually gets. Neither statement alone proves delivery.
func VerifySubjects(ctx context.Context, client *http.Client, rel Release, sums, statement []byte, dir string, payload func(string) bool) error {
	expected, err := checksumSubjects(sums)
	if err != nil {
		return err
	}
	if err := matchProvenance(statement, expected); err != nil {
		return err
	}

	return verifyDelivery(ctx, client, rel, expected, dir, payload)
}

func verifyDelivery(ctx context.Context, client *http.Client, rel Release, expected map[string]string, dir string, payload func(string) bool) error {
	found := false
	for _, asset := range rel.Assets {
		digest, signed := expected[asset.Name]
		if !signed {
			if payload(asset.Name) {
				return fmt.Errorf("unlisted payload %s: %w", asset.Name, ErrVerification)
			}

			continue
		}
		path, err := DownloadReleaseAsset(ctx, client, asset, dir)
		if err != nil {
			return err
		}
		if err := VerifyFileSHA256(path, digest); err != nil {
			return err
		}
		found = found || payload(asset.Name)
		delete(expected, asset.Name)
	}
	if len(expected) != 0 || !found {
		return fmt.Errorf("missing release payload or %d undelivered subjects: %w", len(expected), ErrVerification)
	}

	return nil
}

func checksumSubjects(sums []byte) (map[string]string, error) {
	expected := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(sums), "\n"), "\n") {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || len(digest) != 64 || !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || expected[name] != "" {
			return nil, fmt.Errorf("invalid or duplicate checksum subject %q: %w", name, ErrVerification)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return nil, fmt.Errorf("invalid SHA-256 for %q: %w", name, ErrVerification)
		}
		expected[name] = digest
	}

	return expected, nil
}

func matchProvenance(statement []byte, expected map[string]string) error {
	var doc struct {
		Type          string `json:"_type"`
		PredicateType string `json:"predicateType"`
		Subject       []struct {
			Name   string `json:"name"`
			Digest struct {
				SHA256 string `json:"sha256"`
			} `json:"digest"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(statement, &doc); err != nil {
		return fmt.Errorf("decode provenance: %w", err)
	}
	if doc.Type != "https://in-toto.io/Statement/v1" || doc.PredicateType != "https://slsa.dev/provenance/v1" || len(doc.Subject) != len(expected) {
		return fmt.Errorf("unexpected provenance type or subject count: %w", ErrVerification)
	}
	seen := map[string]bool{}
	for _, subject := range doc.Subject {
		if seen[subject.Name] || subject.Digest.SHA256 == "" || expected[subject.Name] != subject.Digest.SHA256 {
			return fmt.Errorf("provenance disagrees with checksums for %q: %w", subject.Name, ErrVerification)
		}
		seen[subject.Name] = true
	}

	return nil
}
