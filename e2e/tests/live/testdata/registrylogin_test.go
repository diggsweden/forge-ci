// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package probe

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the CLI's fallback, then use only what it persisted. Never follow
// redirects or forward the job credential to a server chosen by a challenge.
func checkRegistryLogin(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile("registry")
	if err != nil {
		t.Fatal(err)
	}
	host := string(raw)
	if host == "" || strings.ContainsAny(host, "/@?# \r\n") {
		t.Fatal("expected registry authority")
	}
	t.Setenv("REGISTRY_PASSWORD", "")
	t.Setenv("REGISTRY_TOKEN", "")
	t.Setenv("REGISTRY_USER", "")
	file := filepath.Join(t.TempDir(), "auth.json")
	cmd := exec.CommandContext(t.Context(), "forge-ci", "container", "login", "--registry", host, "--auth-file", file)
	if err := cmd.Run(); err != nil {
		t.Fatalf("registry login: %v", err)
	}
	var config struct {
		Auths map[string]struct{ Auth string }
	}
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &config) != nil || len(config.Auths) != 1 {
		t.Fatal("expected one registry credential")
	}
	auth := config.Auths[host].Auth
	decoded, err := base64.StdEncoding.DecodeString(auth)
	user, password, ok := strings.Cut(string(decoded), ":")
	gitlab := os.Getenv("GITLAB_CI") == "true"
	token := os.Getenv("JOB_TOKEN")
	if gitlab {
		token = os.Getenv("CI_JOB_TOKEN")
	}
	if err != nil || !ok || user == "" || token == "" || password != token {
		t.Fatal("login did not select the job token")
	}
	verifyRegistryAuth(t, host, "Basic "+auth, gitlab)
	head, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("JOB_TOKEN_PROBES_OK:" + strings.TrimSpace(string(head)))
}

func verifyRegistryAuth(t *testing.T, host, auth string, gitlab bool) {
	t.Helper()
	client := http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := func(url, credential string, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatal("invalid registry endpoint")
		}
		if credential != "" {
			req.Header.Set("Authorization", credential)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("registry request failed")
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != want {
			t.Fatalf("registry HTTP %d, want %d", resp.StatusCode, want)
		}
		return resp
	}
	ping := "https://" + host + "/v2/"
	challenge := get(ping, "", http.StatusUnauthorized).Header.Get("WWW-Authenticate")
	if gitlab {
		server := os.Getenv("CI_SERVER_URL")
		realm := server + "/jwt/auth"
		if !strings.HasPrefix(server, "https://") || challenge != `Bearer realm="`+realm+`",service="container_registry"` {
			t.Fatal("expected GitLab's registry challenge")
		}
		response := get(realm+"?service=container_registry", auth, http.StatusOK)
		var result struct{ Token string }
		if json.NewDecoder(response.Body).Decode(&result) != nil || result.Token == "" {
			t.Fatal("missing registry bearer token")
		}
		auth = "Bearer " + result.Token
	}
	get(ping, auth, http.StatusOK)
}
