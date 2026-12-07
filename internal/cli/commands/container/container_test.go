// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/cli"
	containercmd "github.com/diggsweden/forge-ci/internal/cli/commands/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/cliroot"
	"github.com/diggsweden/forge-ci/internal/testutil/ghaenv"
	"github.com/diggsweden/forge-ci/internal/testutil/glabenv"
	"github.com/diggsweden/forge-ci/internal/testutil/testfs"
)

func TestRefResolveCmd_WritesOutput(t *testing.T) {
	env := ghaenv.Setup(t)
	env.Setenv("CONTAINER_REGISTRY", "ghcr.io")
	env.Setenv("GITHUB_REPOSITORY", "owner/repo")
	env.Setenv("GITHUB_REPOSITORY_OWNER", "owner")

	cmd := containercmd.New()
	if err := cliroot.Run(context.Background(), cmd, []string{"container", "ref", "resolve"}); err != nil {
		t.Fatal(err)
	}

	if got := env.Output("name"); got != "ghcr.io/owner/repo" {
		t.Errorf("name = %q", got)
	}
}

// The check warns and the command still succeeds: the job stays green.
func TestValidateRebuildsCmd_WarnsAndSucceeds(t *testing.T) {
	env := ghaenv.Setup(t)
	fsys := testfs.NewReal(t)
	fsys.WriteFile(".forge-ci/artifacts.yml", []byte(
		"artifacts:\n  - {name: api, project-type: maven}\ncontainers:\n  - {name: api, from: [api]}\n"))
	fsys.WriteFile("Containerfile", []byte("FROM maven AS build\nRUN ./mvnw clean package\n"))
	fsys.Chdir()

	if err := cliroot.Run(context.Background(), containercmd.New(), []string{"container", "validate", "rebuilds"}); err != nil {
		t.Fatalf("a rebuilding Containerfile failed the command: %v", err)
	}

	if want := "Container `api`: `Containerfile` line 2 runs `./mvnw clean package`"; !strings.Contains(env.Summary(), want) {
		t.Errorf("job summary lacks %q:\n%s", want, env.Summary())
	}
}

// A short image name is a warning too: the job stays green.
func TestValidateImageNamesCmd_WarnsAndSucceeds(t *testing.T) {
	env := ghaenv.Setup(t)
	fsys := testfs.NewReal(t)
	fsys.WriteFile(".forge-ci/artifacts.yml", []byte("containers:\n  - {name: api}\n"))
	fsys.WriteFile("Containerfile", []byte("FROM eclipse-temurin:21\n"))
	fsys.Chdir()

	if err := cliroot.Run(context.Background(), containercmd.New(), []string{"container", "validate", "image-names"}); err != nil {
		t.Fatalf("a short image name failed the command: %v", err)
	}

	if want := "`Containerfile` line 1 names the image `eclipse-temurin:21` without a registry"; !strings.Contains(env.Summary(), want) {
		t.Errorf("job summary lacks %q:\n%s", want, env.Summary())
	}
}

// TestCommands_RefuseWhatIsMissingWithItsExitClass pins the exit code the
// shell sees for a refusal, through the same classification main uses, so a
// refusal never reads as the unclassified 70 that says "file a bug". A missing
// flag is the command line's fault and exits 2; a missing secret is the job's
// and exits 77, as `validate auth registry` does.
func TestCommands_RefuseWhatIsMissingWithItsExitClass(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
		exit errs.ExitCodeType
	}{
		{name: "native_build_requires_plan", args: []string{"container", "release-images", "build"}, want: `Required flags "image-plan, image-repository, release-tag, release-sha, arch, created, metadata-dir" not set`, exit: errs.ExitCodeUsage},
		{name: "suffix_extracted_binaries_missing_arch", args: []string{"container", "suffix-extracted-binaries", "--binaries-dir", "./extracted"}, want: `Required flag "arch" not set`, exit: errs.ExitCodeUsage},
		{name: "release_images_rollback_requires_journal", args: []string{"container", "release-images", "rollback", "--registry", "registry.example.com", "--expected-image-repository", "registry.example.com/owner/repo"}, want: "--journal or --state-dir is required", exit: errs.ExitCodeUsage},
		{name: "login_without_a_password", args: []string{"container", "login", "--registry", "registry.example.com", "--registry-username", "ci"}, want: "the registry password is required", exit: errs.ExitCodeNoPerm},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			ghaenv.Setup(t).Setenv("FORGE_CI_PROVIDER", "local")

			err := cliroot.Run(context.Background(), containercmd.New(), testCase.args)
			if err == nil {
				t.Fatal("expected a refusal")
			}

			if !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("err = %v, want substring %q", err, testCase.want)
			}

			if got := errs.ExitCodeFromError(cli.ClassifyError(err)); got != testCase.exit {
				t.Errorf("exit code = %d, want %d", got, testCase.exit)
			}
		})
	}
}

// Rollback deletes the tags its journal names, so a journal naming another
// repository than the one the caller expects is refused before any registry
// is asked or logged in to. The refs point at a closed loopback port: were
// the journal let through, the login would fail there instead.
func TestReleaseImagesRollbackCmd_RefusesAJournalOutsideTheExpectedRepository(t *testing.T) {
	ghaenv.Setup(t)

	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	journal := testfs.NewReal(t).WriteFile("promotion.jsonl", []byte(
		`{"version":2,"source_ref":"127.0.0.1:1/other/repo:staging-v1.2.3@`+digest+`",`+
			`"final_tag":"127.0.0.1:1/other/repo:v1.2.3","candidate_tag":"127.0.0.1:1/other/repo:staging-v1.2.3"}`+"\n"))

	err := cliroot.Run(t.Context(), containercmd.New(), []string{
		"container", "release-images", "rollback", "--dry-run", "--tag", "v1.2.3",
		"--journal", journal, "--registry", "127.0.0.1:1", "--expected-image-repository", "127.0.0.1:1/owner/repo",
	})
	if !errors.Is(err, errs.ErrValidation) || !strings.Contains(err.Error(), "must be under 127.0.0.1:1/owner/repo") {
		t.Fatalf("err = %v, want the repository refusal", err)
	}
}

// A successful login must not be turned into a failure by the step-output
// convenience that follows it.
//
// GitHub and Forgejo runners always provide an output file, so the unconditional
// write there is invisible. GitLab provides none unless the pipeline nominates
// one in $CI_OUTPUT. Returning that sink's error means the credential is
// written, the login has genuinely succeeded, and the command still exits
// non-zero. Found by PAR-REG-5 against a real runner; guarded here so it cannot
// come back without the live tier being run.
func TestLoginCmd_OnGitLabWithoutAnOutputFile_StillSucceeds(t *testing.T) {
	env := glabenv.Setup(t)

	// The pipeline nominated no dotenv report, which is the ordinary case: a job
	// that only logs in has no reason to declare one.
	env.Setenv("CI_OUTPUT", "")
	env.Setenv("FORGE_CI_RUNNER", "gitlab")
	env.Setenv("REGISTRY_TOKEN", "s3cret")

	fsys := testfs.NewReal(t)
	authFile := filepath.Join(filepath.Dir(fsys.WriteFile("anchor", nil)), "auth.json")

	cmd := containercmd.New()

	err := cliroot.Run(context.Background(), cmd, []string{
		"container", "login",
		"--registry", "registry.example.com",
		"--registry-username", "ci",
		"--auth-file", authFile,
	})
	if err != nil {
		t.Fatalf("login failed although the credential was the only thing asked for: %v", err)
	}

	// The credential still has to have been written: degrading the output must
	// not degrade the login itself.
	data, readErr := os.ReadFile(authFile)
	if readErr != nil {
		t.Fatalf("read auth file: %v", readErr)
	}

	want := base64.StdEncoding.EncodeToString([]byte("ci:s3cret"))
	if !strings.Contains(string(data), want) {
		t.Errorf("auth file does not carry the credential\ngot: %s", data)
	}
}

// Login writes credentials for --registry only. Without one it is refused
// and writes nothing: not for a default such as ghcr.io, and not for the host
// of a server URL, so a blanked $CONTAINER_REGISTRY cannot send a forge
// password to another registry.
func TestLoginCmd_TakesTheRegistryOnlyFromRegistry(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		host string // empty: refused
	}{
		{name: "runner env only", args: []string{"container", "login"}},
		{name: "empty registry", args: []string{"container", "login", "--registry", ""}},
		{name: "server url", args: []string{"container", "login", "--server-url", "https://forge.example:8443"}},
		{name: "explicit registry", args: []string{"container", "login", "--registry", "forge.example:8443"}, host: "forge.example:8443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := ghaenv.Setup(t)
			env.Setenv("FORGE_CI_PROVIDER", "local")
			env.Setenv("GITHUB_SERVER_URL", "https://github.com")
			env.Setenv("GITHUB_REPOSITORY", "owner/app")
			env.Setenv("CONTAINER_REGISTRY", "")
			env.Setenv("REGISTRY_TOKEN", "s3cret")

			authFile := filepath.Join(t.TempDir(), "auth.json")
			args := append(slices.Clone(tc.args), "--registry-username", "ci", "--auth-file", authFile)

			err := cliroot.Run(context.Background(), containercmd.New(), args)
			if tc.host == "" {
				if !errors.Is(err, errs.ErrUsage) || !strings.Contains(err.Error(), "--registry") {
					t.Fatalf("login = %v, want a usage error naming --registry", err)
				}

				if _, statErr := os.Stat(authFile); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("a refused login wrote %s: %v", authFile, statErr)
				}

				return
			}

			if err != nil {
				t.Fatalf("login: %v", err)
			}

			var config struct {
				Auths map[string]json.RawMessage `json:"auths"`
			}

			data, err := os.ReadFile(authFile)
			if err != nil {
				t.Fatal(err)
			}

			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatal(err)
			}

			if _, ok := config.Auths[tc.host]; !ok || len(config.Auths) != 1 {
				t.Errorf("auths = %s, want only %s", data, tc.host)
			}
		})
	}
}

// Login publishes the auth file it wrote as the auth-file step output, the
// default path included, so a later step can read it.
func TestLoginCmd_PublishesTheAuthFileItWrote(t *testing.T) {
	env := ghaenv.Setup(t)
	env.Setenv("FORGE_CI_PROVIDER", "local")
	env.Setenv("REGISTRY_TOKEN", "s3cret")

	authFile := filepath.Join(t.TempDir(), "default-auth.json")
	env.Setenv("REGISTRY_AUTH_FILE", authFile)

	if err := cliroot.Run(context.Background(), containercmd.New(), []string{
		"container", "login", "--registry", "registry.example.com", "--registry-username", "ci",
	}); err != nil {
		t.Fatalf("login: %v", err)
	}

	if got := env.Output("auth-file"); got != authFile {
		t.Errorf("auth-file output = %q, want %q", got, authFile)
	}
}

// Runtime planning admits native platforms against the layer's runner
// inputs: a label list with commas is one value, and an arm64 leg whose image
// build runner input is empty is refused with no output.
func TestRuntimeRosterPlanAdmitsAgainstTheRunnerInputs(t *testing.T) {
	env := ghaenv.Setup(t)
	roster := testfs.NewReal(t).WriteFile("images.json", []byte(`[{"target":"go","name":"runtime-go","archs":["amd64","arm64"]}]`))

	plan := func(arm64 string) error {
		return cliroot.Run(context.Background(), containercmd.New(), []string{"container", "release-images", "plan", "--runtime-roster", roster, "--platforms", "linux/amd64,linux/arm64",
			"--runner-input", `build-runs-on-linux-amd64=["self-hosted", "x64"]`, "--runner-input", "build-runs-on-linux-arm64=" + arm64})
	}

	err := plan("")
	if !errors.Is(err, errs.ErrUsage) || !strings.Contains(err.Error(), "build-runs-on-linux-arm64") {
		t.Fatalf("an arm64 leg without an arm64 runner input: err = %v, want a usage error naming the input", err)
	}

	if got := env.Output("matrix-json"); got != "" {
		t.Errorf("a refused plan emitted matrix-json = %s", got)
	}

	if err := plan(`["self-hosted", "arm64"]`); err != nil {
		t.Fatal(err)
	}

	if got := env.Output("matrix-json"); got != `[{"platform":"linux/amd64","suffix":"amd64"},{"platform":"linux/arm64","suffix":"arm64"}]` {
		t.Errorf("matrix-json = %s", got)
	}
}
