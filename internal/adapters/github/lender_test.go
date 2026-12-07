// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/lender"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

type dispatchCall struct {
	path, authorization string
	body                map[string]any
}

type lenderTransport func(*http.Request) (*http.Response, error)

func (transport lenderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestLender_ReturnsTheCloudDispatchRunID(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		code int
		body string
		want int64
	}{
		{"run details", http.StatusOK, `{"workflow_run_id":42}`, 42},
		{"legacy acknowledgment", http.StatusNoContent, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", Token: runcontext.OperatorCredential("lender-test")}
			lend.HTTPClient = &http.Client{Transport: lenderTransport(func(req *http.Request) (*http.Response, error) {
				var dispatch struct {
					Ref           string `json:"ref"`
					ReturnDetails bool   `json:"return_run_details"`
				}
				if err := json.NewDecoder(req.Body).Decode(&dispatch); err != nil {
					t.Fatal(err)
				}

				if req.Method != http.MethodPost || req.URL.String() != "https://api.github.com/repos/acme/lender/actions/workflows/lend-runner.yml/dispatches" || dispatch.Ref != "main" || !dispatch.ReturnDetails {
					t.Fatalf("unexpected dispatch: %s %s %+v", req.Method, req.URL, dispatch)
				}

				return &http.Response{StatusCode: tc.code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.body)), Request: req}, nil
			})}

			got, err := lend.Request(t.Context(), lender.Request{Platform: lender.LinuxAMD64, TTL: 20 * time.Minute})
			if err != nil || got.RunID != tc.want {
				t.Fatalf("dispatch = %+v, %v; want run ID %d", got, err, tc.want)
			}
		})
	}
}

func lenderServer(t *testing.T, status int, calls *[]dispatchCall) *httptest.Server {
	t.Helper()

	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)

		var body map[string]any

		_ = json.Unmarshal(raw, &body)
		*calls = append(*calls, dispatchCall{path: request.Method + " " + request.URL.Path, authorization: request.Header.Get("Authorization"), body: body})

		if status != http.StatusNoContent {
			response.Header().Set("Content-Type", "application/json")
		}

		response.WriteHeader(status)

		if status != http.StatusNoContent {
			_, _ = io.WriteString(response, `{"message":"refused"}`)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestLender_RejectsUnsafeAPIRootBeforeTransport(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"http://git.example.test/api/v3", "http://127.0.0.1/api/v3", "https://user@git.example.test/api/v3", "https://git.example.test/api/v3?other=1", "https://git.example.test/api/v3#fragment"} {
		lend := &github.Lender{APIBase: base, Token: runcontext.OperatorCredential("lender-canary"), HTTPClient: &http.Client{Transport: lenderTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("an unsafe API root reached the transport")

			return nil, errs.ErrValidation
		})}}
		if _, err := lend.Request(t.Context(), lender.Request{Platform: lender.LinuxAMD64, TTL: 20 * time.Minute}); !errors.Is(err, errs.ErrUsage) {
			t.Errorf("API base %q: got %v, want usage error", base, err)
		}
	}
}

func TestLender_DispatchesTheLenderWorkflowWithArchitectureAndWait(t *testing.T) {
	t.Parallel()

	var calls []dispatchCall

	server := lenderServer(t, http.StatusNoContent, &calls)
	lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", APIBase: server.URL, HTTPClient: server.Client(), Token: runcontext.OperatorCredential("lender-canary")}

	if _, err := lend.Request(t.Context(), lender.Request{Platform: lender.LinuxARM64, TTL: 20 * time.Minute}); err != nil {
		t.Fatal(err)
	}

	if len(calls) != 1 {
		t.Fatalf("calls=%+v, want one dispatch", calls)
	}

	call := calls[0]
	if call.path != "POST /repos/acme/lender/actions/workflows/lend-runner.yml/dispatches" || call.authorization != "Bearer lender-canary" {
		t.Errorf("call=%+v", call)
	}

	// A Linux request keeps the one input every lend-runner.yml declares.
	inputs, _ := call.body["inputs"].(map[string]any)
	if call.body["ref"] != "main" || len(inputs) != 2 || inputs["arch"] != "arm64" || inputs["ttl-minutes"] != "20" {
		t.Errorf("body=%v, want ref main and only arch arm64, ttl-minutes 20", call.body)
	}

	if got := lend.Name(); got != "github:acme/lender" {
		t.Errorf("name=%q", got)
	}
}

func TestLender_DispatchesAMacOSRequestByPlatform(t *testing.T) {
	t.Parallel()

	var calls []dispatchCall

	server := lenderServer(t, http.StatusNoContent, &calls)
	lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", APIBase: server.URL, HTTPClient: server.Client(), Token: runcontext.OperatorCredential("lender-canary")}

	if _, err := lend.Request(t.Context(), lender.Request{Platform: lender.DarwinARM64, TTL: 30 * time.Minute}); err != nil {
		t.Fatal(err)
	}

	if len(calls) != 1 {
		t.Fatalf("calls=%+v, want one dispatch", calls)
	}

	inputs, _ := calls[0].body["inputs"].(map[string]any)
	if len(inputs) != 2 || inputs["platform"] != "darwin/arm64" || inputs["ttl-minutes"] != "30" {
		t.Errorf("inputs=%v, want only platform darwin/arm64, ttl-minutes 30", inputs)
	}
}

// A lend-runner.yml from before macOS lending declares no platform input,
// and GitHub refuses the dispatch with 422; the error says what to update.
func TestLender_NamesAnOutdatedLenderWorkflow(t *testing.T) {
	t.Parallel()

	var calls []dispatchCall

	server := lenderServer(t, http.StatusUnprocessableEntity, &calls)
	lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", APIBase: server.URL, HTTPClient: server.Client(), Token: runcontext.OperatorCredential("lender-canary")}

	_, err := lend.Request(t.Context(), lender.Request{Platform: lender.DarwinARM64, TTL: 20 * time.Minute})
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("err=%v, want ErrValidation", err)
	}

	for _, want := range []string{"darwin/arm64", "examples/runner-lender/github-actions/lend-runner.yml", "refused"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err=%q lacks %q", err.Error(), want)
		}
	}
}

// A runner-issued token is bound to the forge that issued it. The dispatch
// goes to GitHub from a job on another forge, so such a token is withheld
// and nothing is sent.
func TestLender_WithholdsACredentialBoundToAnotherForge(t *testing.T) {
	t.Parallel()

	var calls []dispatchCall

	server := lenderServer(t, http.StatusNoContent, &calls)
	bound := runcontext.Token().Resolve(envMap{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://codefloe.com", "GITHUB_TOKEN": "forgejo-job-canary"}.lookup)
	lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", APIBase: server.URL, HTTPClient: server.Client(), Token: bound}

	_, err := lend.Request(t.Context(), lender.Request{Platform: lender.LinuxAMD64, TTL: 20 * time.Minute})
	if !errors.Is(err, errs.ErrUsage) || !strings.Contains(err.Error(), "--token-file") {
		t.Fatalf("err=%v, want a usage error naming --token-file", err)
	}

	if len(calls) != 0 {
		t.Errorf("a bound credential reached the lender: %+v", calls)
	}
}

func TestLender_ClassifiesGitHubsAnswers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status int
		want   error
		detail string
	}{
		{http.StatusNotFound, errs.ErrMissingInput, "lend-runner.yml on branch main of acme/lender"},
		{http.StatusForbidden, errs.ErrPermissionDenied, ""},
		{http.StatusUnprocessableEntity, errs.ErrValidation, ""},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()

			var calls []dispatchCall

			server := lenderServer(t, tc.status, &calls)
			lend := &github.Lender{Owner: "acme", Repository: "lender", Ref: "main", APIBase: server.URL, HTTPClient: server.Client(), Token: runcontext.OperatorCredential("lender-canary")}

			_, err := lend.Request(t.Context(), lender.Request{Platform: lender.LinuxAMD64, TTL: 20 * time.Minute})
			if !errors.Is(err, tc.want) {
				t.Fatalf("status %d: err=%v, want %v", tc.status, err, tc.want)
			}

			if !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("err=%q lacks %q", err.Error(), tc.detail)
			}
		})
	}
}

type envMap map[string]string

func (m envMap) lookup(key string) string { return m[key] }
