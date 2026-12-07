// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	rootcli "github.com/diggsweden/forge-ci/internal/cli"
)

// On a Forgejo runner, a stray GitLab project path in the job's environment
// does not choose the release the files go to: the command resolves the
// repository once, from --repository, and the upload targets that one.
func TestAttachmentsRoot_UploadTargetsTheGivenRepositoryNotAStrayProjectPath(t *testing.T) {
	env := provenanceRootEnv(t, "forgejo")

	var (
		mu       sync.Mutex
		requests []string
	)

	replies := map[string]struct {
		status int
		body   string
	}{
		"GET /api/v1/repos/own/repo/releases/tags/v1":                    {http.StatusOK, `{"id":42}`},
		"GET /api/v1/repos/own/repo/releases/42/assets?limit=100&page=1": {http.StatusOK, `[]`},
		"POST /api/v1/repos/own/repo/releases/42/assets":                 {http.StatusCreated, `{"id":3,"name":"app.tgz"}`},
	}

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		key := request.Method + " " + request.URL.RequestURI()

		mu.Lock()

		requests = append(requests, key)
		mu.Unlock()

		reply, ok := replies[key]
		if !ok {
			reply.status, reply.body = http.StatusNotFound, `{"message":"not here"}`
		}

		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(reply.status)
		_, _ = response.Write([]byte(reply.body))
	}))
	t.Cleanup(server.Close)

	// GITLAB_CI makes the stray CI_PROJECT_PATH the run context's first
	// repository, ahead of FORGEJO_REPOSITORY: only --repository keeps the
	// upload on own/repo.
	t.Setenv("FORGEJO_SERVER_URL", server.URL)
	t.Setenv("FORGEJO_REPOSITORY", "own/repo")
	t.Setenv("FORGEJO_TOKEN", "tok")
	t.Setenv("CI_SERVER_URL", "")
	t.Setenv("GITLAB_CI", "true")
	t.Setenv("CI_PROJECT_PATH", "evil/x")
	require.NoError(t, os.WriteFile(env.Path("app.tgz"), []byte("asset"), 0o600))

	command := rootcli.New(rootcli.BuildInfo{Version: "dev"})
	command.Writer, command.ErrWriter = os.Stdout, os.Stderr

	require.NoError(t, command.Run(t.Context(), []string{"forge-ci", "--provider", "forgejo", "--format", "text",
		"release", "attachments", "upload", "--repository", "own/repo", "--tag", "v1", "--pattern", "app.tgz"}))

	mu.Lock()
	defer mu.Unlock()

	require.Equal(t, []string{
		"GET /api/v1/repos/own/repo/releases/tags/v1",
		"GET /api/v1/repos/own/repo/releases/42/assets?limit=100&page=1",
		"POST /api/v1/repos/own/repo/releases/42/assets",
	}, requests)
}
