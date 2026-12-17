// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type labHTTP interface {
	Authorize(req *http.Request)
	HTTP() *http.Client
}

var errNotFound = errors.New("resource not found")

func labGetJSON(ctx context.Context, client labHTTP, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return err
	}

	client.Authorize(req)

	resp, err := client.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GET %s HTTP 404: %w: %w", endpoint, ErrHTTPStatus, errNotFound)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

		return fmt.Errorf("GET %s HTTP %d (%s): %w", endpoint, resp.StatusCode, strings.TrimSpace(string(body)), ErrHTTPStatus)
	}

	return json.NewDecoder(resp.Body).Decode(out)
}

func labGetText(ctx context.Context, client labHTTP, endpoint string, maxBytes int64) (string, error) {
	body, err := labGetBytes(ctx, client, endpoint, maxBytes)

	return string(body), err
}

func labGetBytes(ctx context.Context, client labHTTP, endpoint string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, err
	}

	client.Authorize(req)

	resp, err := client.HTTP().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s HTTP %d: %w", endpoint, resp.StatusCode, ErrHTTPStatus)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("response exceeds %d bytes: %w", maxBytes, ErrVerification)
	}

	return body, nil
}

func labSendJSON(ctx context.Context, client labHTTP, method, endpoint string, body any) error {
	return labExchangeJSON(ctx, client, method, endpoint, body, nil)
}

func labExchangeJSON(ctx context.Context, client labHTTP, method, endpoint string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	client.Authorize(req)

	resp, err := client.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Variable and secret APIs can echo the submitted value in an error.
		return fmt.Errorf("%s %s HTTP %d: %w", method, endpoint, resp.StatusCode, ErrHTTPStatus)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}

	return nil
}
