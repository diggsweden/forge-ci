// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-github/v91/github"
)

type seedTransport func(*http.Request) (*http.Response, error)

func (f seedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitHubSelfBuildSeed(t *testing.T) {
	const candidate = "1111111111111111111111111111111111111111"
	dir := t.TempDir()
	var history strings.Builder
	for i := range 201 {
		fmt.Fprintf(&history, "%040d\n", i+1)
	}
	script := `#!/bin/sh
case "$*" in
  "status --porcelain --untracked-files=normal") ;;
  "-C $2 rev-parse HEAD") echo ` + candidate + ` ;;
  "-C $2 rev-parse --is-shallow-repository") echo false ;;
  "-C $2 rev-list --first-parent --reverse ` + candidate + `^") echo '` + history.String() + `' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	source := SelfBuildSource{dir: dir, SHA: candidate}
	for _, tc := range []struct{ fault, want string }{
		{"success", "off 100 200 201 default on candidate"},
		{"unacknowledged", ""},
		{"replacement", ""},
		{"private", ""},
		{"nonempty", ""},
		{"disabled", ""},
		{"missing-switch", "off"},
		{"replaced-during-seed", "off 100"},
		{"partial", "off 100 200"},
		{"wrong-parent", "off 100 200 201 default"},
		{"wrong-default", "off 100 200 201 default"},
		{"policy-drift", "off 100 200 201 default on"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			seed, events := seedFixture(t, tc.fault, candidate, nil)
			err := seed.push(t.Context(), source, nil)
			if (err == nil) != (tc.fault == "success") || strings.Join(*events, " ") != tc.want {
				t.Fatalf("writes %v, error %v; want %q", *events, err, tc.want)
			}
		})
	}
}

func TestGitHubMetaHistorySeed(t *testing.T) {
	source, err := githubMetaSource(t.Context(), t.TempDir(), map[string]string{"README.md": "consumer\n"})
	if err != nil {
		t.Fatal(err)
	}
	history, err := source.selfBuildHistory(t.Context())
	if err != nil || len(history) != 600 {
		t.Fatalf("got %d ancestors: %v", len(history), err)
	}
	seed, events := seedFixture(t, "success", source.SHA, history)
	if err = seed.push(t.Context(), source, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*events, " ") != "off 100 200 300 400 500 600 on candidate" {
		t.Fatalf("unexpected main pushes %v", *events)
	}
	seed.metaHistory = false
	if seed.acknowledged() {
		t.Fatal("self-build accepted a lifecycle repository")
	}
}

func seedFixture(t *testing.T, fault, candidate string, history []string) (githubSelfBuild, *[]string) {
	t.Helper()
	name, target, parent := "fci-self-build-01234567", "self-build", fmt.Sprintf("%040d", 201)
	if history != nil {
		name, target, parent = "fci-gh-lifecycle-01234567", "main", history[len(history)-1]
	}
	full := githubTrialOrg + "/" + name
	repo := Repo{Owner: githubTrialOrg, Name: name, ID: 42, CloneURL: "https://github.com/" + full + ".git"}
	var events []string
	enabled, branch, allowed := fault != "disabled", "main", "selected"
	transport := seedTransport(func(req *http.Request) (*http.Response, error) {
		status, body := 200, "{}"
		switch req.Method + " " + strings.TrimPrefix(req.URL.Path, "/repos/"+full) {
		case "GET /repositories/42":
			id := 42
			if fault == "replacement" || fault == "replaced-during-seed" && slices.Contains(events, "100") {
				id++
			}
			body = fmt.Sprintf(`{"id":%d,"full_name":%q,"owner":{"id":%d},"private":%t,"visibility":"public","clone_url":%q,"default_branch":%q}`,
				id, full, githubTrialOrgID, fault == "private", repo.CloneURL, branch)
		case "GET /commits":
			status, body = 409, `{"message":"Git Repository is empty."}`
			if fault == "nonempty" {
				status, body = 200, `[{}]`
			}
		case "GET /actions/permissions":
			body = fmt.Sprintf(`{"enabled":%t,"allowed_actions":%q,"sha_pinning_required":true}`, enabled, allowed)
			if fault == "missing-switch" && !enabled {
				body = "{}"
			}
		case "PUT /actions/permissions":
			enabled = !enabled
			checkSeedBody(t, req, fmt.Sprintf(`{"enabled":%t}`, enabled))
			if enabled {
				events = append(events, "on")
				if fault == "policy-drift" {
					allowed = "all"
				}
			} else {
				events = append(events, "off")
			}
			status, body = 204, ""
		case "PATCH ":
			checkSeedBody(t, req, `{"default_branch":"self-build"}`)
			events = append(events, "default")
			if fault != "wrong-default" {
				branch = "self-build"
			}
		case "GET /git/ref/heads/" + target:
			if fault != "wrong-parent" {
				body = fmt.Sprintf(`{"object":{"sha":%q}}`, parent)
			}
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		}

		return &http.Response{StatusCode: status, Request: req, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	api, err := github.NewClient(github.WithHTTPClient(&http.Client{Transport: transport}))
	if err != nil {
		t.Fatal(err)
	}
	if fault != "unacknowledged" {
		repo.Handle = &githubScratch{repoID: repo.ID, actions: api.Actions}
	}
	git := func(_ context.Context, _ string, args ...string) error {
		if len(args) != 4 || !slices.Equal(args[:3], []string{"push", "--no-follow-tags", repo.CloneURL}) ||
			!strings.HasSuffix(args[3], ":refs/heads/"+target) {
			t.Fatalf("unexpected git command %v", args)
		}
		sha := strings.TrimSuffix(args[3], ":refs/heads/"+target)
		switch {
		case sha == candidate:
			events = append(events, "candidate")
		case history != nil:
			events = append(events, strconv.Itoa(slices.Index(history, sha)+1))
		default:
			events = append(events, strings.TrimLeft(sha, "0"))
		}
		if fault == "partial" && sha == fmt.Sprintf("%040d", 200) {
			return ErrVerification
		}

		return nil
	}

	return githubSelfBuild{api: api, repo: repo, git: git, metaHistory: history != nil}, &events
}

func checkSeedBody(t *testing.T, req *http.Request, want string) {
	t.Helper()
	body, err := io.ReadAll(req.Body)
	if err != nil || strings.TrimSpace(string(body)) != want {
		t.Fatalf("request body %q, err %v; want %q", body, err, want)
	}
}
