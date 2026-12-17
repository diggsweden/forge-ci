// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Copied into the scratch consumer and run explicitly with the job token.
package probe

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPrivateAccess(t *testing.T) {
	config, err := os.ReadFile("target")
	if err != nil {
		t.Fatal(err)
	}
	api, other, ok := strings.Cut(string(config), "\n")
	if !ok || !strings.HasPrefix(api, "https://") || other == "" {
		t.Fatal("expected the lab HTTPS API and a private control repository")
	}
	own, token := os.Getenv("SOURCE_REPO"), os.Getenv("JOB_TOKEN")
	header, prefix := "Authorization", "token "
	base, branch := api+"/repos/", "/branches/main"
	gitlab := own == ""
	if gitlab {
		own, token = os.Getenv("CI_PROJECT_ID"), os.Getenv("CI_JOB_TOKEN")
		header, prefix = "JOB-TOKEN", ""
		// GitLab job tokens can list branches but cannot fetch one by name.
		base, branch = api+"/projects/", "/repository/branches"
	}
	if own == "" || own == other || token == "" {
		t.Fatal("expected distinct repositories and a runner credential")
	}
	client := http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := func(path string, authenticated bool) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if authenticated {
			req.Header.Set(header, prefix+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && path == own+branch && authenticated {
			checkMain(t, json.NewDecoder(resp.Body), gitlab)
		}
		return resp.StatusCode
	}
	if code := get(own+branch, false); code != 401 && code != 403 && code != 404 {
		t.Fatalf("anonymous private branch: HTTP %d", code)
	}
	paths := []string{branch}
	if !gitlab {
		paths = append(paths, "") // Forgejo repository metadata control.
	}
	for _, path := range paths {
		if code := get(own+path, true); code != 200 {
			t.Fatalf("own repository%s: HTTP %d", path, code)
		}
		if code := get(other+path, true); code != 403 && code != 404 {
			t.Fatalf("other private repository%s: HTTP %d", path, code)
		}
	}
	checkRegistryLogin(t)
}

func checkMain(t *testing.T, decoder *json.Decoder, gitlab bool) {
	t.Helper()
	type branch struct{ Name string }
	var branches []branch
	if gitlab {
		if err := decoder.Decode(&branches); err != nil {
			t.Fatal(err)
		}
	} else {
		branches = make([]branch, 1)
		if err := decoder.Decode(&branches[0]); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range branches {
		if b.Name == "main" {
			return
		}
	}
	t.Fatal("job token did not return the private main branch")
}
