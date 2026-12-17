// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package httpretry_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/diggsweden/forge-ci/internal/adapters/httpretry"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func stalledBody(w http.ResponseWriter, req *http.Request) {
	_, _ = w.Write([]byte{'x'})
	_ = http.NewResponseController(w).Flush()

	<-req.Context().Done()
}

func fetch(ctx context.Context, client *http.Client, url string, transfer *httpretry.Transfer) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}

	if transfer != nil {
		client = transfer.Client(client)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}

	defer func() { _ = resp.Body.Close() }()

	var body io.Reader = resp.Body
	if transfer != nil {
		body = transfer.Reader(body)
	}

	got, err := io.ReadAll(body)

	return len(got), err
}

// Use virtual time for the gap between bytes. A busy runner can deschedule
// a loopback server for longer than the stall timeout.
func movingResponse(req *http.Request) (*http.Response, error) {
	body, writer := io.Pipe()

	go func() {
		defer func() { _ = writer.Close() }()

		for range 10 {
			select {
			case <-req.Context().Done():
				_ = writer.CloseWithError(req.Context().Err())

				return
			case <-time.After(40 * time.Millisecond):
			}

			if _, err := writer.Write([]byte{'x'}); err != nil {
				return
			}
		}
	}()

	return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
}

func TestTransfer_ABodyThatKeepsMovingOutlivesTheClientTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{Timeout: 150 * time.Millisecond, Transport: roundTripFunc(movingResponse)}
		if _, err := fetch(t.Context(), client, testURL, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("400ms body under a 150ms client timeout: got %v, want deadline exceeded", err)
		}

		ctx, transfer := httpretry.StartTransfer(t.Context(), 150*time.Millisecond)
		defer transfer.Stop()

		n, err := fetch(ctx, client, testURL, transfer)
		if err != nil || n != 10 {
			t.Fatalf("transfer read %d bytes, err %v; want all 10", n, err)
		}
	})
}

func TestTransfer_AStalledBodySaysItStalled(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(stalledBody))
	t.Cleanup(srv.Close)

	ctx, transfer := httpretry.StartTransfer(context.Background(), 100*time.Millisecond)
	defer transfer.Stop()

	_, err := fetch(ctx, &http.Client{}, srv.URL, transfer)

	err = transfer.Err(err)
	if !errors.Is(err, httpretry.ErrStalled) || !errors.Is(err, errs.ErrDependencyUnavailable) {
		t.Fatalf("stalled body error = %v, want ErrStalled and ErrDependencyUnavailable", err)
	}
}

func TestTransfer_ErrLeavesOtherErrorsAlone(t *testing.T) {
	t.Parallel()

	_, transfer := httpretry.StartTransfer(context.Background(), time.Hour)
	defer transfer.Stop()

	if got := transfer.Err(io.ErrUnexpectedEOF); !errors.Is(got, io.ErrUnexpectedEOF) {
		t.Fatalf("Err = %v, want the error it was given", got)
	}

	if transfer.Err(nil) != nil {
		t.Fatal("Err(nil) is not nil")
	}
}

func TestTransfer_RewindsAnUploadAfterARefusedMutation(t *testing.T) {
	t.Parallel()

	const payload = "artifact bytes to replay"

	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != payload {
			t.Errorf("upload body = %q, err %v; want %q", body, err, payload)
		}

		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)

			return
		}

		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)

	ctx, transfer := httpretry.StartTransfer(t.Context(), time.Minute)
	defer transfer.Stop()

	req, err := http.NewRequestWithContext(httpretry.ReplayRefusedMutation(ctx), http.MethodPut,
		srv.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}

	client := httpretry.NewClient(time.Second, httpretry.NewTransport(httpretry.Config{
		MaxAttempts:               3,
		BaseDelay:                 time.Millisecond,
		RetryInternalServerErrors: true,
	}))

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated || attempts.Load() != 3 {
		t.Fatalf("upload status = %d, attempts = %d; want 201 after 3 attempts", resp.StatusCode, attempts.Load())
	}
}

func TestTransfer_ClientLeavesTheGivenClientBounded(t *testing.T) {
	t.Parallel()

	_, transfer := httpretry.StartTransfer(context.Background(), time.Hour)
	defer transfer.Stop()

	client := &http.Client{Timeout: time.Second}
	if transfer.Client(client).Timeout != 0 || client.Timeout != time.Second {
		t.Fatal("Client must return an unbounded copy and leave the API client's Timeout alone")
	}
}
