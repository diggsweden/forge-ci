// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// TestSecurity_TokenExitClasses distinguishes an owned private repository,
// a deliberately invalid fixture credential, and an absent repository.
func TestSecurity_TokenExitClasses(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		ep := endpointOf(t, driver)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			binary := buildLabCLI(t)
			repo := auxRepo(workContext(t), t, driver, "auth-control")
			slug := repo.Owner + "/" + repo.Name
			for _, tc := range []struct {
				name, project, token string
				code                 int
			}{
				{"owner", slug, ep.Credential.Token, 0},
				{"refused", slug, "gpl-" + strings.Repeat("0", 60) + "0bad", 77},
				{"absent", slug + "-absent", ep.Credential.Token, 66},
			} {
				cmd := exec.CommandContext(workContext(t), binary, "validate", "auth", "token", "--token-file", "-", "--repository", tc.project, "--server-url", ep.WebBaseURL)
				cmd.Dir = t.TempDir()
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SSL_CERT_FILE=" + suite.session.CAFile(), "FORGE_CI_PROVIDER=" + driver.Name()}
				cmd.Stdin = strings.NewReader(tc.token)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
					t.Fatalf("%s: expected exit %d: %v", tc.name, tc.code, err)
				}
				message := string(out) + stderr.String()
				if exposesToken(message, ep.Credential.Username, tc.token) {
					t.Fatalf("%s: unsafe diagnostic", tc.name)
				}
				if tc.code != 0 {
					checkTokenDiagnostic(t, tc.code, stderr.String())
				}
			}
		})
	}
}

func checkTokenDiagnostic(t *testing.T, code int, stderr string) {
	t.Helper()
	reason := strings.ToLower(stderr)
	for _, crash := range []string{"panic:", "goroutine ", "runtime error"} {
		if strings.Contains(reason, crash) {
			t.Fatal("token validation reported an internal crash")
		}
	}
	subjects := []string{"token", "permission", "denied", "auth"}
	if code == 66 {
		subjects = append(subjects, "repo", "project", "not found")
	}
	for _, subject := range subjects {
		if strings.Contains(reason, subject) {
			return
		}
	}
	t.Fatalf("exit %d: stderr did not identify the failed input", code)
}

// Unpadded Base64 also matches the prefix of its padded form.
func exposesToken(text, username, token string) bool {
	if strings.Contains(text, token) || strings.Contains(text, url.QueryEscape(token)) || strings.Contains(text, url.PathEscape(token)) {
		return true
	}
	for _, value := range []string{token, username + ":" + token} {
		for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if strings.Contains(text, encoding.EncodeToString([]byte(value))) {
				return true
			}
		}
	}

	return false
}

func TestOfflineCredentialOutput(t *testing.T) {
	const token = "a?b/c+d"
	for _, text := range []string{"token a?b/c+d", "a%3Fb%2Fc%2Bd", "a%3Fb%2Fc+d", "YT9iL2MrZA==", "Basic dTphP2IvYytk"} {
		if !exposesToken(text, "u", token) {
			t.Errorf("missed fixture disclosure: %s", text)
		}
	}
	if exposesToken("permission denied for u", "u", token) {
		t.Fatal("ordinary refusal mistaken for credential disclosure")
	}
}

// TestSecurity_RefuseTamperedRequest checks an unsigned annotated request.
func TestSecurity_RefuseTamperedRequest(t *testing.T) {
	session, drivers := openLabDrivers(t)

	signer, err := live.GenerateSSHSigner("forge-ci-e2e@example.invalid")
	if err != nil {
		t.Fatalf("generate ssh signer: %v", err)
	}

	for _, driver := range drivers {
		d, ok := driver.(*live.ForgejoDriver)
		if !ok {
			t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) { t.Skip("requires Forgejo request verification") })

			continue
		}

		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			overlays := buildLabOverlays(t, session, d, "go", "e2e-go-cli", signer.AllowedSigners)
			checkRequestRefusal(t, d, live.RepoOpts{}, overlays, nil, "error: no signature found")
		})
	}
}

// A correctly signed tag is insufficient when the requested tree trusts a
// different key for the same principal, or has no trust file at all.
func TestForgejoLayer_PrepareReleaseRefusesAnUntrustedRequest(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo request verification")
			}
			requester, err := live.GenerateSSHSigner("")
			if err != nil {
				t.Fatal(err)
			}
			other, err := live.GenerateSSHSigner(requester.Principal)
			if err != nil {
				t.Fatal(err)
			}
			for _, visibility := range []string{"public", "private"} {
				t.Run(liveCase(t, visibility), func(t *testing.T) {
					for _, tc := range []struct{ name, trust, refusal string }{
						{"wrong-allowed-signer", other.AllowedSigners, "signature is valid but signer is not in allowed_signers"},
						{"missing-allowed-signers", "", "verify-release-request: allowed signers must be a non-empty regular file without symlinks: .forge-ci/allowed_signers"},
					} {
						t.Run(liveCase(t, tc.name), func(t *testing.T) {
							overlays := buildLabOverlays(t, session, d, "go", "e2e-go-cli", tc.trust)
							checkRequestRefusal(t, d, live.RepoOpts{Private: visibility == "private"}, overlays, requester, tc.refusal)
						})
					}
				})
			}
		})
	}
}

func checkRequestRefusal(t *testing.T, d *live.ForgejoDriver, opts live.RepoOpts, overlays map[string]string, requester *live.SSHSigner, reason string) {
	t.Helper()
	const tag = "release-request/v9.9.9"
	setup, _ := setupRelease(t, d, "go", "e2e-go-cli", overlays)
	spec := live.Scenario{
		Label: "request-trust", RepoOpts: releaseRepoOpts(d, opts), FixtureDir: fixturePath(t, "go-cli"),
		BeforePush: setup,
		Trigger: live.Trigger{Kind: live.TriggerTag, Workflow: "release-workflow.yml", BaseBranch: "main",
			Tag: tag, Overlays: overlays, Timeout: 15 * time.Minute},
		RejectionReason: reason,
	}
	if requester != nil {
		spec.Trigger.SigningKeyPEM = requester.PrivateKeyPEM
	}
	run := refusedForgejoRelease(t, d, spec, "Prepare: release commit and tag", "Build: release files", "Publish: signed release")
	git := fixtureGit(workContext(t), t, d, t.TempDir())
	git("clone", "--mirror", run.Repo.CloneURL, ".")
	if git("for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags") != "refs/heads/main\nrefs/tags/"+tag ||
		git("rev-parse", "refs/heads/main") != run.HeadSHA || git("rev-parse", "refs/tags/"+tag+"^{commit}") != run.HeadSHA ||
		git("cat-file", "-t", "refs/tags/"+tag) != "tag" {
		t.Fatal("refusal changed the requested history or ref inventory")
	}
	if requester != nil {
		allowed := filepath.Join(t.TempDir(), "allowed_signers")
		if err := os.WriteFile(allowed, []byte(requester.AllowedSigners), 0o600); err != nil {
			t.Fatal(err)
		}
		git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", tag)
	} else if strings.Contains(git("cat-file", "tag", tag), "BEGIN SSH SIGNATURE") {
		t.Fatal("expected an unsigned request")
	}
	ids, err := d.RunArtifacts(workContext(t), run, "release-changelog")
	if err != nil {
		t.Fatal(err)
	}
	body, err := d.ArtifactZip(workContext(t), run.Repo, ids["release-changelog"], 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.ReadArtifactZip(body, "", map[string]int64{"CHANGELOG.md": 1 << 20, "commit-msg.txt": 1 << 20}, 2<<20); err != nil {
		t.Fatal(err)
	}
}

func refusedForgejoRelease(t *testing.T, d *live.ForgejoDriver, spec live.Scenario, rejected string, withheld ...string) live.RunResult {
	t.Helper()
	layer := publishedLayerFor(t, suite.session, d)
	before, err := d.OwnerInventory(workContext(t))
	if err != nil {
		t.Fatal(err)
	}
	run := live.RunScenario(workContext(t), t, d, spec)
	if err := d.VerifyReleaseRefusal(workContext(t), run, before, layer.RunnerTags, spec.RejectionReason, rejected, withheld...); err != nil {
		t.Fatal(err)
	}

	return run
}

// TestSecurity_RejectPreseededProvenance proves a consumer repository cannot
// smuggle pre-seeded fake provenance or signature files into a release.
func TestSecurity_RejectPreseededProvenance(t *testing.T) {
	session, drivers := openLabDrivers(t)

	signer, err := live.GenerateSSHSigner("forge-ci-e2e@example.invalid")
	if err != nil {
		t.Fatalf("generate ssh signer: %v", err)
	}

	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			overlays := buildLabOverlays(t, session, driver, "go", "e2e-go-cli", signer.AllowedSigners)
			setup, bot := setupRelease(t, driver, "go", "e2e-go-cli", overlays)
			spec := live.Scenario{
				Label:      "sec-preseeded-prov",
				RepoOpts:   releaseRepoOpts(driver, live.RepoOpts{}),
				FixtureDir: fixturePath(t, "go-cli"),
				BeforePush: setup,
				Trigger: live.Trigger{
					Kind:          live.TriggerTag,
					Workflow:      "release-workflow.yml",
					BaseBranch:    "main",
					Tag:           "release-request/v0.1.0",
					SigningKeyPEM: signer.PrivateKeyPEM,
					Overlays:      overlays,
					Timeout:       20 * time.Minute,
				},
				RejectionReason: "unsigned dist must not hold dist/slsa-provenance.intoto.json: signing writes it",
			}
			// Inject after declaration, so the build cannot clean away the probe.
			const inject = `printf '%s\n' '{"payloadType":"application/vnd.in-toto+json","payload":"e30="}' > dist/slsa-provenance.intoto.json`
			var run live.RunResult
			switch d := driver.(type) {
			case *live.GitLabDriver:
				overlays[".forge-ci/build-release.sh"] += "\nif [[ -z \"${FORGE_CI_BUILD_FAMILY:-}\" ]]; then\n  " + inject + "\nfi\n"
				spec.RejectionEvidence = d.UnsignedHandoffEvidence
				run = live.RunScenario(workContext(t), t, d, spec)
			case *live.ForgejoDriver:
				const file = ".forgejo/workflows/release-workflow.yml"
				const upload = "      - name: Upload dist/"
				if strings.Count(overlays[file], upload) != 1 {
					t.Fatal("missing unique artifact upload step")
				}
				overlays[file] = strings.Replace(overlays[file], upload, "      - run: |\n          "+inject+"\n"+upload, 1)
				run = refusedForgejoRelease(t, d, spec, "Sign: files and images", "Promote: images", "Publish: release", "Publish: packages", "Publish: tidy up")
			default:
				t.Fatal("unsupported release provider")
			}
			// Preparation pushes the release commit and tag before the build.
			mirror := t.TempDir()
			commit := checkReleaseRefs(t, driver, run, mirror)
			if bot != nil {
				checkReleaseSigner(workContext(t), t, mirror, commit, "refs/tags/"+releaseTag, bot)
			}
		})
	}
}

// TestSecurity_PrivateAccessAndJobTokenIsolation verifies that private scratch
// repositories can check out and build via scoped job credentials while
// denying the job token read access to a second private scratch project.
func TestSecurity_PrivateAccessAndJobTokenIsolation(t *testing.T) {
	session, drivers := openLabDrivers(t)

	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			overlays := buildLabOverlays(t, session, driver, "go", "e2e-go-cli", "")
			other := auxRepo(workContext(t), t, driver, "private-control")
			if _, err := driver.PushTree(workContext(t), other, t.TempDir(), live.Trigger{
				Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{"README.md": "private control\n"},
			}); err != nil {
				t.Fatalf("seed private control: %v", err)
			}
			overlays["_probe/access_test.go"] = privateBranchProbe
			overlays["_probe/registry_test.go"] = registryLoginProbe
			overlays["_probe/registry"] = registryHost(t, driver)
			api := strings.TrimRight(endpointOf(t, driver).APIBaseURL, "/")
			if driver.Name() == "forgejo" {
				overlays["_probe/target"] = api + "\n" + other.Owner + "/" + other.Name
				overlays[".forgejo/workflows/pullrequest.yml"] += `      - name: Check job token scope
        env:
          JOB_TOKEN: ${{ forgejo.token }}
          FORGEJO_TOKEN: ${{ forgejo.token }}
          FORGE_CI_PROVIDER: forgejo
          SOURCE_REPO: ${{ forgejo.repository }}
        run: go test -v -count=1 ./_probe
`
			} else {
				overlays["_probe/target"] = fmt.Sprintf("%s\n%d", api, other.ID)
				overlays[".gitlab-ci.yml"] += "        - GOCACHE=/tmp/go-cache GOMODCACHE=/tmp/go-mod go test -v -count=1 ./_probe\n"
			}

			spec := consumerPR(t, overlays)
			spec.Label = "sec-private-pr"
			spec.RepoOpts.Private = true
			run := runQualityGate(t, driver, spec)
			layer := publishedLayerFor(t, session, driver)
			job := "check"
			if driver.Name() == "forgejo" {
				job = "Quality checks"
			}
			verifyJobMarker(t, driver, run, job, "JOB_TOKEN_PROBES_OK:"+run.HeadSHA, layer.RunnerTags)
		})
	}
}

//go:embed testdata/privateaccess_test.go
var privateBranchProbe string

//go:embed testdata/registrylogin_test.go
var registryLoginProbe string
