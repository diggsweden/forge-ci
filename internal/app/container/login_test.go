// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func readAuth(t *testing.T, path, registry string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	var doc struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("parse: %v", err)
	}

	return doc.Auths[registry].Auth
}

func TestRegistryLogin_WritesAuthFile0600(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "nested", "config.json")

	err := appcontainer.RegistryLogin(io.Discard, appcontainer.RegistryLoginInput{
		Registry: "ghcr.io",
		Username: "publisher",
		Password: "s3cret",
		AuthFile: path,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := readAuth(t, path, "ghcr.io"); got != base64.StdEncoding.EncodeToString([]byte("publisher:s3cret")) {
		t.Errorf("auth entry = %q", got)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("auth file perm = %o, want 600", perm)
	}

	// The directory created for it is owner-only too.
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}

	if perm := dir.Mode().Perm(); perm != 0o700 {
		t.Errorf("auth dir perm = %o, want 700", perm)
	}
}

func TestRegistryLoginConcurrentWrites_PreserveAllCredentials(t *testing.T) {
	t.Parallel()

	const loginCount = 40

	path := filepath.Join(t.TempDir(), "config.json")
	errorsByLogin := make(chan error, loginCount)

	var waitGroup sync.WaitGroup

	for index := range loginCount {
		waitGroup.Go(func() {
			registry := fmt.Sprintf("registry-%d.example", index)
			errorsByLogin <- appcontainer.RegistryLogin(io.Discard, appcontainer.RegistryLoginInput{
				Registry: registry,
				Username: "user",
				Password: "password",
				AuthFile: path,
			})
		})
	}

	waitGroup.Wait()
	close(errorsByLogin)

	for err := range errorsByLogin {
		if err != nil {
			t.Fatal(err)
		}
	}

	for index := range loginCount {
		registry := fmt.Sprintf("registry-%d.example", index)
		if got := readAuth(t, path, registry); got == "" {
			t.Errorf("credential for %s was lost", registry)
		}
	}
}

// The command resolves where credentials go; the app writes where it is
// told, says where, and refuses to guess.
func TestRegistryLogin_ReportsThePathAndRefusesNone(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.json")

	var log bytes.Buffer

	if err := appcontainer.RegistryLogin(&log, appcontainer.RegistryLoginInput{
		Registry: "ghcr.io", Username: "u", Password: "p", AuthFile: path,
	}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(log.String(), path) {
		t.Errorf("log does not name the auth file: %s", log.String())
	}

	err := appcontainer.RegistryLogin(io.Discard, appcontainer.RegistryLoginInput{Registry: "ghcr.io", Username: "u", Password: "p"})
	if !errors.Is(err, errs.ErrUsage) {
		t.Fatalf("err = %v, want ErrUsage for no auth file", err)
	}
}
