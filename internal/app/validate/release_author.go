// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/git"
)

// ReleaseAuthorInput holds the release commit identity and optional SSH host
// key pin validated before preparing a release.
type ReleaseAuthorInput struct {
	Name              string
	Email             string
	RequireSSHHostPin bool
	HostKeyPin        string
}

// The release-author problems name the field and the expected form, never
// the value: a value may be private.
var (
	errReleaseAuthorName  = errors.New("COMMIT_AUTHOR_NAME (bot-name) must be a nonblank, single-line Git author name without angle brackets")
	errReleaseAuthorEmail = errors.New("COMMIT_AUTHOR_EMAIL (bot-email) must be a bare email address")
	errReleaseHostKeyPin  = errors.New("RELEASE_GIT_HOST_KEY_FINGERPRINT must be a SHA256:<base64> fingerprint without a hostname or comment")
)

// ReleaseAuthor validates the release commit author identity and, when
// required, the pinned SSH host key fingerprint without echoing input values.
func ReleaseAuthor(in ReleaseAuthorInput) error {
	err := errors.Join(
		releaseAuthorNameProblem(in.Name),
		releaseAuthorEmailProblem(in.Email),
		releaseHostKeyPinProblem(in.RequireSSHHostPin, in.HostKeyPin),
	)
	if err != nil {
		return fmt.Errorf("release author: %w: %w", err, errs.ErrValidation)
	}

	return nil
}

func releaseAuthorNameProblem(name string) error {
	singleLine := !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})

	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "<>") || !singleLine {
		return errReleaseAuthorName
	}

	return nil
}

func releaseAuthorEmailProblem(email string) error {
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || address.Name != "" || strings.ContainsFunc(email, unicode.IsSpace) {
		return errReleaseAuthorEmail
	}

	return nil
}

// releaseHostKeyPinProblem reports a malformed pin when an SSH push needs
// one. The parser error may contain the input, so it is not passed on.
func releaseHostKeyPinProblem(required bool, pin string) error {
	if !required {
		return nil
	}

	if _, err := git.ParseHostKeyPin(pin); err != nil {
		return errReleaseHostKeyPin
	}

	return nil
}
