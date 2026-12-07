// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package hostedblob transfers checksum-pinned hosted build inputs using a
// short-lived signed URL issued by an operator-approved storage provider.
package hostedblob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const maxBytes = 64 << 20

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Request struct {
	Direction, Origin, URLFile, File, SHA256 string
}

type Receipt struct {
	Direction string `json:"direction"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
}

func Transfer(ctx context.Context, input Request) (Receipt, error) {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return Receipt{}, errors.New("default HTTPS transport is unavailable")
	}
	transport = transport.Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Minute}
	return transfer(ctx, client, input)
}

func transfer(ctx context.Context, client *http.Client, in Request) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if (in.Direction != "upload" && in.Direction != "download") || !sha256Hex.MatchString(in.SHA256) || in.File == "" {
		return Receipt{}, fmt.Errorf("supply upload or download, a file, and the expected lowercase SHA-256: %w", errs.ErrUsage)
	}
	origin, err := url.Parse(in.Origin)
	if err != nil || !isHTTPS(origin) || (origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" || origin.ForceQuery {
		return Receipt{}, fmt.Errorf("storage origin must be an HTTPS origin without a path or query: %w", errs.ErrUsage)
	}
	secret, err := readRegular(in.URLFile, 16<<10, true)
	if err != nil {
		return Receipt{}, fmt.Errorf("signed URL requires a small owner-only regular file: %w", errs.ErrValidation)
	}
	defer clear(secret)
	location, err := url.Parse(strings.TrimRight(string(secret), "\r\n"))
	if err != nil || !isHTTPS(location) || !strings.EqualFold(location.Host, origin.Host) || location.Path == "" || location.Path == "/" || location.RawQuery == "" {
		return Receipt{}, fmt.Errorf("signed URL does not match the approved storage origin and object endpoint: %w", errs.ErrValidation)
	}
	var data []byte
	method := http.MethodGet
	if in.Direction == "upload" {
		method = http.MethodPut
		data, err = readRegular(in.File, maxBytes, false)
		if err != nil || !matchesDigest(data, in.SHA256) {
			return Receipt{}, fmt.Errorf("source file is unavailable, oversized or does not match expected SHA-256: %w", errs.ErrValidation)
		}
	} else if _, err := os.Lstat(in.File); !errors.Is(err, os.ErrNotExist) {
		return Receipt{}, fmt.Errorf("download destination must be a new file: %w", errs.ErrValidation)
	}
	request, err := http.NewRequestWithContext(ctx, method, location.String(), bytes.NewReader(data))
	if err != nil {
		return Receipt{}, fmt.Errorf("invalid signed object request: %w", errs.ErrValidation)
	}
	// Do not replay a PUT after an uncertain network failure, or redirect a
	// request whose URL is itself a credential.
	request.GetBody = nil
	request.Header.Set("Accept-Encoding", "identity")
	bound := *client
	bound.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := bound.Do(request) //nolint:gosec // HTTPS origin is admitted separately and redirects are disabled.
	if err != nil {
		if ctx.Err() != nil {
			return Receipt{}, ctx.Err()
		}
		return Receipt{}, errors.New("storage request failed; reconcile any uncertain upload before retrying")
	}
	defer func() { _ = response.Body.Close() }()
	if in.Direction == "upload" {
		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusNoContent {
			return Receipt{}, fmt.Errorf("storage upload returned HTTP %d", response.StatusCode)
		}
	} else {
		if response.StatusCode != http.StatusOK || response.ContentLength > maxBytes ||
			(response.Header.Get("Content-Encoding") != "" && response.Header.Get("Content-Encoding") != "identity") {
			return Receipt{}, fmt.Errorf("storage download refused (HTTP %d or unsupported response size/encoding)", response.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
		if err != nil || !matchesDigest(data, in.SHA256) {
			return Receipt{}, fmt.Errorf("download size or SHA-256 did not match: %w", errs.ErrValidation)
		}
		if err := publish(in.File, data); err != nil {
			return Receipt{}, fmt.Errorf("save verified download without overwriting destination: %w", err)
		}
	}
	return Receipt{Direction: in.Direction, Bytes: len(data), SHA256: in.SHA256}, nil
}

func isHTTPS(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Opaque == "" && u.Fragment == ""
}

func matchesDigest(data []byte, expected string) bool {
	return len(data) > 0 && len(data) <= maxBytes && fmt.Sprintf("%x", sha256.Sum256(data)) == expected
}

func readRegular(name string, limit int64, private bool) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit || (private && info.Mode().Perm()&0o077 != 0) {
		return nil, errs.ErrValidation
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if len(body) == 0 || int64(len(body)) > limit {
		return nil, errs.ErrValidation
	}
	return body, err
}

func publish(name string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".forge-ci-blob-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), name)
}
