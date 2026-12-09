// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package config

import (
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// ReleaseSettings holds non-security static release configuration declared in
// `.forge-ci/artifacts.yml` under `release:`. Security-bearing inputs (signer
// images, enforcement flags, runner labels, key digests) intentionally do NOT
// live here — they stay literal workflow inputs under ADR-0002.
type ReleaseSettings struct {
	ChangelogCreator string `json:"changelog_creator,omitempty"  yaml:"changelog-creator,omitempty"`
	ChangelogConfig  string `json:"changelog_config,omitempty"   yaml:"changelog-config,omitempty"`
	CommitBodyConfig string `json:"commit_body_config,omitempty" yaml:"commit-body-config,omitempty"`
	BotName          string `json:"bot_name,omitempty"           yaml:"bot-name,omitempty"`
	BotEmail         string `json:"bot_email,omitempty"          yaml:"bot-email,omitempty"`
	AssetRetention   *int   `json:"asset_retention,omitempty"    yaml:"asset-retention,omitempty"`
}

// Validate checks every set field of ReleaseSettings. A nil receiver is valid
// (every field is optional and falls back to workflow defaults).
func (r *ReleaseSettings) Validate() error {
	if r == nil {
		return nil
	}

	switch r.ChangelogCreator {
	case "", "git-cliff", "git-chglog", "none":
	default:
		return fmt.Errorf("release.changelog-creator %q must be git-cliff, git-chglog, or none: %w", r.ChangelogCreator, errs.ErrInvalidConfig)
	}

	if err := validateRepoRelativePath("release.changelog-config", r.ChangelogConfig); err != nil {
		return err
	}

	if err := validateRepoRelativePath("release.commit-body-config", r.CommitBodyConfig); err != nil {
		return err
	}

	if err := validateBotIdentity(r.BotName, r.BotEmail); err != nil {
		return err
	}

	if r.AssetRetention != nil && *r.AssetRetention < 1 {
		return fmt.Errorf("release.asset-retention must be at least 1 (got %d): %w", *r.AssetRetention, errs.ErrInvalidConfig)
	}

	return nil
}

func validateBotIdentity(name, email string) error {
	if name != "" && (strings.ContainsAny(name, "'") || hasControlRune(name)) {
		return fmt.Errorf("release.bot-name %q contains forbidden characters: %w", name, errs.ErrInvalidConfig)
	}

	if email != "" && (strings.ContainsAny(email, "' \t\r\n") || hasControlRune(email) || strings.Count(email, "@") != 1 || strings.HasPrefix(email, "@") || strings.HasSuffix(email, "@")) {
		return fmt.Errorf("release.bot-email %q must be a single email address: %w", email, errs.ErrInvalidConfig)
	}

	return nil
}

func validateRepoRelativePath(field, raw string) error {
	if raw == "" {
		return nil
	}

	if strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") || hasControlRune(raw) {
		return fmt.Errorf("%s %q must be a relative repository path: %w", field, raw, errs.ErrInvalidConfig)
	}

	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("%s %q must not escape the repository root: %w", field, raw, errs.ErrInvalidConfig)
	}

	return nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}

	return false
}
