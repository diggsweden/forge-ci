// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package cosign_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/internal/adapters/cosign"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	domainrelease "github.com/diggsweden/forge-ci/internal/domain/release"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
)

// refusingAdapter is the adapter for tests whose request must be refused
// before cosign runs. Its cosign is a recording stand-in, and the test fails if
// anything invoked it. These tests used cosign.New(), which runs whatever cosign
// is on PATH and reads the transparency setting from the environment, so a
// check that stopped refusing ran the host's cosign instead of failing -- and
// the errors.Is assertion alone could still pass on the error that run
// produced.
func refusingAdapter(t *testing.T) *cosign.Adapter {
	t.Helper()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	t.Cleanup(func() {
		if invs := bins.Invocations("cosign"); len(invs) != 0 {
			t.Errorf("cosign ran %d time(s) for a request that must be refused first: %+v", len(invs), invs)
		}
	})

	return &cosign.Adapter{Bin: bins.Path("cosign")}
}

func TestSignBlob_KeylessArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
		OIDCIssuer: "https://token.actions.githubusercontent.com",
	}, nil)
	if err != nil {
		t.Fatalf("SignBlob: %v", err)
	}

	invs := bins.Invocations("cosign")
	if len(invs) != 1 {
		t.Fatalf("expected 1 cosign invocation, got %d", len(invs))
	}

	// The issuer is named in the signing config, not on argv: cosign 3.x
	// deprecated --oidc-issuer and refuses it alongside a config.
	want := []string{
		"sign-blob", "--yes",
		"--bundle", "app.tgz.bundle",
		"--signing-config", invs[0].Args[slices.Index(invs[0].Args, "--signing-config")+1],
		"app.tgz",
	}
	if !slices.Equal(invs[0].Args, want) {
		t.Errorf("argv:\n got=%v\nwant=%v", invs[0].Args, want)
	}
}

func TestPublicKey_AuthConfigIsPrivateAndRemovedAfterTheChildExits(t *testing.T) {
	t.Parallel()

	for _, exit := range []int{0, 7} {
		t.Run(strconv.Itoa(exit), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()

			authFile, capture := filepath.Join(dir, "auth.json"), filepath.Join(dir, "used-config")
			if err := os.WriteFile(authFile, []byte(`{"auths":{}}`), 0o600); err != nil {
				t.Fatal(err)
			}

			bins := mockbinary.New(t)
			bins.Add("cosign", fmt.Sprintf(`
set -eu
test "$MARKER" = kept
cmp -s "$DOCKER_CONFIG/config.json" %q
# GNU and BSD stat use different format flags; check the real permission bits.
mode() { stat -c %%a "$1" 2>/dev/null || stat -f %%Lp "$1"; }
test "$(mode "$DOCKER_CONFIG")" = 700
test "$(mode "$DOCKER_CONFIG/config.json")" = 600
printf '%%s' "$DOCKER_CONFIG" > %q
exit %d
`, authFile, capture, exit))

			environment := []string{"PATH=" + os.Getenv("PATH"), "MARKER=kept", "DOCKER_CONFIG=" + dir}
			adapter := &cosign.Adapter{Bin: bins.Path("cosign"), AuthFile: authFile, Env: slices.Clone(environment)}

			err := adapter.PublicKey(t.Context(), "./release.key", new(strings.Builder), nil)
			if (err == nil) != (exit == 0) {
				t.Fatalf("child exit %d: %v", exit, err)
			}

			used, readErr := os.ReadFile(capture)
			if readErr != nil {
				t.Fatal(readErr)
			}

			if _, statErr := os.Stat(string(used)); !os.IsNotExist(statErr) {
				t.Fatalf("private auth config remains after child exit: %v", statErr)
			}

			if !slices.Equal(adapter.Env, environment) {
				t.Fatal("the run changed the adapter's captured environment")
			}
		})
	}
}

func TestSignBlob_KeylessNoIssuerOmitsFlag(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	if err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, nil); err != nil {
		t.Fatalf("SignBlob: %v", err)
	}

	got := bins.Invocations("cosign")[0].Args
	if slices.Contains(got, "--oidc-issuer") {
		t.Errorf("empty OIDCIssuer must NOT produce --oidc-issuer flag; argv=%v", got)
	}
}

func TestSignBlob_KMSArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		KeyRef:     "hashivault://transit/keys/release",
	}, nil)
	if err != nil {
		t.Fatalf("SignBlob: %v", err)
	}

	want := []string{
		"sign-blob", "--yes",
		"--bundle", "app.tgz.bundle",
		"--key", "hashivault://transit/keys/release",
		"app.tgz",
	}

	got := bins.Invocations("cosign")[0].Args
	if !slices.Equal(got, want) {
		t.Errorf("argv:\n got=%v\nwant=%v", got, want)
	}
}

func TestSignBlob_RejectsKeylessWithKey(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
		KeyRef:     "awskms:///alias/X",
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("keyless + KeyRef should be rejected as ErrUsage, got %v", err)
	}
}

func TestSignBlob_RejectsNonKeylessWithoutKey(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("non-keyless without KeyRef should be rejected as ErrUsage, got %v", err)
	}
}

func TestSignBlob_RejectsIssuerInKMSMode(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		OIDCIssuer: "https://example",
		KeyRef:     "awskms:///alias/X",
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("KMS + OIDCIssuer should be rejected as ErrUsage, got %v", err)
	}
}

func TestSignBlob_PropagatesCosignFailure(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", "exit 1")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, nil)
	if err == nil {
		t.Fatal("expected non-nil error when cosign exits 1")
	}

	if !strings.Contains(err.Error(), "cosign") {
		t.Errorf("error must mention cosign for diagnosability; got %v", err)
	}
}

func TestSignBlob_RedactsKeyMaterialFromStderr(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", `cat <<EOF >&2
-----BEGIN OPENSSH PRIVATE KEY-----
NEVER-SHOULD-LEAK
-----END OPENSSH PRIVATE KEY-----
EOF
exit 1`)

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	var captured bytes.Buffer

	_ = a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, &captured)

	if strings.Contains(captured.String(), "NEVER-SHOULD-LEAK") {
		t.Errorf("redactor missed PEM private-key block; captured:\n%s", captured.String())
	}

	if !strings.Contains(captured.String(), "redacted") {
		t.Errorf("redaction notice missing; captured:\n%s", captured.String())
	}
}

// A keyless verify names the GitHub workflow repository only when the request
// does: GitHub pins whose run signed through it, the other forges through the
// SAN.
func TestVerifyBlob_KeylessArgvShape(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		issuer     string
		repository string
		pinned     []string
	}{
		"other forges":      {issuer: "https://gitlab.com"},
		"github repository": {issuer: "https://token.actions.githubusercontent.com", repository: "acme/app", pinned: []string{"--certificate-github-workflow-repository", "acme/app"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			bins := mockbinary.New(t)
			bins.Add("cosign", ":")

			a := &cosign.Adapter{Bin: bins.Path("cosign"), RetryDelay: time.Millisecond}

			err := a.VerifyBlob(context.Background(), cosign.VerifyBlobInput{
				Artifact:                     "app.tgz",
				BundlePath:                   "app.tgz.bundle",
				Keyless:                      true,
				CertIdentityRegexp:           "^https://github.com/diggsweden/",
				CertOIDCIssuer:               tc.issuer,
				CertGitHubWorkflowRepository: tc.repository,
			}, nil)
			if err != nil {
				t.Fatalf("VerifyBlob: %v", err)
			}

			want := []string{
				"verify-blob",
				"--bundle", "app.tgz.bundle",
				"--new-bundle-format",
				"--certificate-identity-regexp", "^https://github.com/diggsweden/",
				"--certificate-oidc-issuer", tc.issuer,
			}
			want = append(append(want, tc.pinned...), "app.tgz")

			got := bins.Invocations("cosign")[0].Args
			if !slices.Equal(got, want) {
				t.Errorf("verify argv:\n got=%v\nwant=%v", got, want)
			}
		})
	}
}

func TestVerifyBlob_KMSArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.VerifyBlob(context.Background(), cosign.VerifyBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		KeyRef:     "./release-pubkey.pem",
	}, nil)
	if err != nil {
		t.Fatalf("VerifyBlob: %v", err)
	}

	want := []string{
		"verify-blob",
		"--bundle", "app.tgz.bundle",
		"--new-bundle-format",
		"--key", "./release-pubkey.pem",
		"app.tgz",
	}

	got := bins.Invocations("cosign")[0].Args
	if !slices.Equal(got, want) {
		t.Errorf("verify argv:\n got=%v\nwant=%v", got, want)
	}
}

const testImageDigest = "ghcr.io/examplescope/app@sha256:1111111111111111111111111111111111111111111111111111111111111111"

func TestSignImage_KeylessArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef:   testImageDigest,
		Recursive:  true,
		Keyless:    true,
		OIDCIssuer: "https://token.actions.githubusercontent.com",
	}, nil)
	if err != nil {
		t.Fatalf("SignImage: %v", err)
	}

	got := bins.Invocations("cosign")[0].Args

	want := []string{
		"sign", "--yes",
		"--signing-config", got[slices.Index(got, "--signing-config")+1],
		"--recursive",
		testImageDigest,
	}

	if !slices.Equal(got, want) {
		t.Errorf("argv:\n got=%v\nwant=%v", got, want)
	}
}

func TestSignImage_KMSArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef:  testImageDigest,
		Recursive: true,
		KeyRef:    "hashivault://transit/keys/release",
	}, nil)
	if err != nil {
		t.Fatalf("SignImage: %v", err)
	}

	want := []string{
		"sign", "--yes", "--recursive",
		"--key", "hashivault://transit/keys/release",
		testImageDigest,
	}

	got := bins.Invocations("cosign")[0].Args
	if !slices.Equal(got, want) {
		t.Errorf("argv:\n got=%v\nwant=%v", got, want)
	}
}

func TestSignImage_NonRecursiveOmitsFlag(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	if err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef: testImageDigest,
		KeyRef:   "awskms:///alias/X",
	}, nil); err != nil {
		t.Fatalf("SignImage: %v", err)
	}

	got := bins.Invocations("cosign")[0].Args
	if slices.Contains(got, "--recursive") {
		t.Errorf("Recursive=false must NOT add --recursive; argv=%v", got)
	}
}

func TestSignImage_RejectsMutableTag(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef: "ghcr.io/examplescope/app:latest", // tag, not digest
		Keyless:  true,
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("mutable tag must be rejected as ErrUsage (cosign refuses to sign mutable tags), got %v", err)
	}
}

func TestSignImage_RejectsKeylessWithKey(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef: testImageDigest,
		Keyless:  true,
		KeyRef:   "awskms:///alias/X",
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("keyless + KeyRef should be rejected as ErrUsage, got %v", err)
	}
}

func TestSignImage_RejectsNonKeylessWithoutKey(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.SignImage(context.Background(), cosign.SignImageInput{
		ImageRef: testImageDigest,
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("non-keyless without KeyRef should be rejected as ErrUsage, got %v", err)
	}
}

func TestVerifyImage_KeylessArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.VerifyImage(context.Background(), cosign.VerifyImageInput{
		ImageRef:                     testImageDigest,
		Keyless:                      true,
		CertIdentityRegexp:           "^https://github.com/diggsweden/",
		CertOIDCIssuer:               "https://token.actions.githubusercontent.com",
		CertGitHubWorkflowRepository: "acme/app",
	}, nil)
	if err != nil {
		t.Fatalf("VerifyImage: %v", err)
	}

	want := []string{
		"verify",
		"--certificate-identity-regexp", "^https://github.com/diggsweden/",
		"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
		"--certificate-github-workflow-repository", "acme/app",
		testImageDigest,
	}

	got := bins.Invocations("cosign")[0].Args
	if !slices.Equal(got, want) {
		t.Errorf("verify argv:\n got=%v\nwant=%v", got, want)
	}
}

func TestVerifyImage_KMSArgvShape(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.VerifyImage(context.Background(), cosign.VerifyImageInput{
		ImageRef: testImageDigest,
		KeyRef:   "./release-pubkey.pem",
	}, nil)
	if err != nil {
		t.Fatalf("VerifyImage: %v", err)
	}

	want := []string{
		"verify",
		"--key", "./release-pubkey.pem",
		testImageDigest,
	}

	got := bins.Invocations("cosign")[0].Args
	if !slices.Equal(got, want) {
		t.Errorf("verify argv:\n got=%v\nwant=%v", got, want)
	}
}

func TestVerifyImage_RejectsMutableTag(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.VerifyImage(context.Background(), cosign.VerifyImageInput{
		ImageRef: "ghcr.io/examplescope/app:v1.0.0",
		KeyRef:   "./pubkey.pem",
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("mutable tag must be rejected (verify must pin to digest), got %v", err)
	}
}

func TestVerifyBlob_RejectsKeylessWithoutIdentity(t *testing.T) {
	t.Parallel()

	a := refusingAdapter(t)

	err := a.VerifyBlob(context.Background(), cosign.VerifyBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, nil)
	if !errors.Is(err, errs.ErrUsage) {
		t.Errorf("keyless verify without identity constraints must reject as ErrUsage, got %v", err)
	}
}

// A self-hosted Sigstore is reached through the signing config, which is the
// only channel cosign 3.x still listens on.
//
// --fulcio-url and --oidc-issuer are deprecated in cosign 3.x and refused
// alongside a signing config, which this adapter passes whenever the
// transparency log is off. The combination a self-hosted deployment runs cannot
// go through those flags at all, so the argv must not carry them.
func TestSignBlob_KeylessSelfHostedSigstoreArgvShape(t *testing.T) {
	t.Parallel()

	captured := filepath.Join(t.TempDir(), "signing-config.json")

	bins := mockbinary.New(t)
	// The adapter removes the document when the call returns, which is correct
	// and makes it unreadable afterwards -- so the fake cosign keeps a copy
	// while it exists, the same way a real one would read it.
	bins.Add("cosign", `while [ $# -gt 0 ]; do
  if [ "$1" = "--signing-config" ]; then cp "$2" `+captured+`; fi
  shift
done`)

	a := &cosign.Adapter{Bin: bins.Path("cosign")}

	err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
		OIDCIssuer: "https://gitlab.example.internal",
		FulcioURL:  "https://fulcio.example.internal",
	}, nil)
	if err != nil {
		t.Fatalf("SignBlob: %v", err)
	}

	got := bins.Invocations("cosign")[0].Args

	// The deprecated flags must not appear at all: cosign rejects the run
	// outright when they accompany a config.
	for _, deprecated := range []string{"--fulcio-url", "--rekor-url", "--oidc-issuer"} {
		if slices.Contains(got, deprecated) {
			t.Errorf("argv carries %s, which cosign 3.x refuses alongside --signing-config: %v", deprecated, got)
		}
	}

	if !slices.Contains(got, "--signing-config") {
		t.Fatalf("no --signing-config in argv: %v", got)
	}

	// The document is the assertion, not the flag: a config naming none of the
	// services would satisfy the flag and send the run to public Sigstore.
	document, readErr := os.ReadFile(captured)
	if readErr != nil {
		t.Fatalf("read signing config: %v", readErr)
	}

	for _, want := range []string{"https://fulcio.example.internal", "https://gitlab.example.internal"} {
		if !strings.Contains(string(document), want) {
			t.Errorf("signing config does not name %s:\n%s", want, document)
		}
	}
}

// With every service at its default and the log on, cosign's own configuration
// is correct, so the run must carry no config at all -- passing one could only
// diverge from what cosign would have done.
func TestSignBlob_KeylessWithoutEndpointsOmitsThem(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", ":")

	a := &cosign.Adapter{Bin: bins.Path("cosign"), Transparency: domainrelease.TransparencyPublic}

	if err := a.SignBlob(context.Background(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, nil); err != nil {
		t.Fatalf("SignBlob: %v", err)
	}

	got := bins.Invocations("cosign")[0].Args
	for _, flag := range []string{"--fulcio-url", "--rekor-url", "--oidc-issuer", "--signing-config"} {
		if slices.Contains(got, flag) {
			t.Errorf("argv carries %s with nothing configured: %v", flag, got)
		}
	}
}

// A cosign that exits nonzero is a failed verification for every verify entry
// point. Each caller treats a nil error as "verified", so an adapter that
// swallowed the exit status would pass unsigned artifacts.
func TestVerify_EveryVerifySubcommandReportsACosignFailure(t *testing.T) {
	t.Parallel()

	for _, verb := range verifyVerbs() {
		t.Run(verb.name, func(t *testing.T) {
			t.Parallel()

			bins := mockbinary.New(t)
			bins.Add("cosign", "exit 1")

			if err := verb.call(&cosign.Adapter{Bin: bins.Path("cosign")}); err == nil {
				t.Fatalf("%s reported success although cosign exited 1", verb.name)
			}

			if invs := bins.Invocations("cosign"); len(invs) != 1 || invs[0].Args[0] != verb.name {
				t.Errorf("invocations = %+v, want one %s", invs, verb.name)
			}
		})
	}
}

// An env:// key isolates the child for real: the allowed key arrives and an
// unrelated secret does not. The constructor tests read Adapter.Env; this one
// reads what the subprocess was given.
func TestForKeyRef_ChildReceivesOnlyTheIsolatedEnvironment(t *testing.T) {
	// No t.Parallel(): t.Setenv is incompatible with parallel tests.
	t.Setenv("MY_SIGNING_KEY", "k")
	t.Setenv("GPG_PRIVATE_KEY", "leak-me")

	bins := mockbinary.New(t)
	bins.Add("cosign", `[ "${MY_SIGNING_KEY-}" = k ] || { echo "key missing" >&2; exit 3; }
[ -z "${GPG_PRIVATE_KEY+set}" ] || { echo "unrelated secret present" >&2; exit 4; }`)

	signer := cosign.ForKeyRef("env://MY_SIGNING_KEY")
	signer.Bin = bins.Path("cosign")

	var stderr bytes.Buffer

	err := signer.SignBlob(t.Context(), cosign.SignBlobInput{
		Artifact: "app.tgz", BundlePath: "app.tgz.bundle", KeyRef: "env://MY_SIGNING_KEY",
	}, &stderr)
	if err != nil {
		t.Fatalf("SignBlob: %v: %s", err, stderr.String())
	}
}

// A slow Rekor makes cosign's client retry an upload the log has already
// accepted, and the retry fails with a conflict against cosign's own entry.
// That once failed four runtime-image attestations at the same moment, and a
// timestamp authority timeout failed another. The adapter signs once more
// after such a transient failure, and only after one.
func TestAttestImage_SignsAgainOnlyAfterATransientFailure(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		message string
		runs    int
		ok      bool
	}{
		{"conflict", `[POST /api/v1/log/entries][409] createLogEntryConflict {"code":409}`, 2, true},
		// The v0.90.0 runtime image signing lost a run to this.
		{"timestamp authority timeout", `error signing bundle: Post "https://timestamp.sigstore.dev/api/v1/timestamp": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, 2, true},
		{"rekor unavailable", `[POST /api/v1/log/entries][503] createLogEntryDefault`, 2, true},
		{"other failure", "error: rejected by the registry", 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			state := filepath.Join(t.TempDir(), "failed-once")
			bins := mockbinary.New(t)
			bins.Add("cosign", "if [ ! -e '"+state+"' ]; then : > '"+state+"'; printf '%s\\n' '"+test.message+"' >&2; exit 1; fi")

			a := &cosign.Adapter{Bin: bins.Path("cosign"), RetryDelay: time.Millisecond}

			err := a.AttestImage(t.Context(), cosign.AttestImageInput{
				ImageRef: "ghcr.io/o/app@sha256:" + strings.Repeat("a", 64), KeyRef: "k.key",
				PredicateType: "cyclonedx", PredicatePath: "sbom.json",
			}, nil)
			if (err == nil) != test.ok {
				t.Fatalf("err = %v, want success %t", err, test.ok)
			}

			if runs := len(bins.Invocations("cosign")); runs != test.runs {
				t.Fatalf("cosign ran %d times, want %d", runs, test.runs)
			}
		})
	}
}

// A signing that ends on a host cosign could not reach is an unavailable
// dependency. A verification never is, whatever cosign says: the same line
// under verify-blob is a validation failure, and so is an identity of the
// certificate that is spelled like a transport failure.
func TestCosign_OnlySigningEndsAsAnUnavailableDependency(t *testing.T) {
	t.Parallel()

	const (
		unreached = `Error: Get "https://registry.example/v2/": dial tcp: lookup registry.example: no such host`
		identity  = `Error: none of the expected identities matched what was in the certificate, got subjects [dial tcp: lookup evil.example: no such host] with issuer https://issuer.example`
	)

	sign := func(a *cosign.Adapter) error {
		return a.SignBlob(context.Background(), cosign.SignBlobInput{Artifact: "app.tgz", BundlePath: "app.tgz.bundle", Keyless: true}, nil)
	}
	verify := func(a *cosign.Adapter) error {
		return a.VerifyBlob(context.Background(), cosign.VerifyBlobInput{
			Artifact: "app.tgz", BundlePath: "app.tgz.bundle", Keyless: true,
			CertIdentityRegexp: "^https://forge.example/org/", CertOIDCIssuer: "https://issuer.example",
		}, nil)
	}

	for _, scenario := range []struct {
		name, said string
		run        func(*cosign.Adapter) error
		want       error
	}{
		{"sign, a host not reached", unreached, sign, errs.ErrDependencyUnavailable},
		{"verify, a host not reached", unreached, verify, errs.ErrValidation},
		{"verify, an identity that names a host", identity, verify, errs.ErrValidation},
	} {
		bins := mockbinary.New(t)
		bins.Add("cosign", `printf '%s\n' '`+scenario.said+`' 'main.go:74: error during command execution' >&2; exit 1`)

		err := scenario.run(&cosign.Adapter{Bin: bins.Path("cosign")})
		if err == nil || !errors.Is(err, scenario.want) || errs.ExitCodeFromError(err) != errs.ExitCodeFromError(scenario.want) {
			t.Errorf("%s: err = %v, want %v", scenario.name, err, scenario.want)
		}
	}
}

func TestSignBlob_RetriesTransientRekor500AndSucceeds(t *testing.T) {
	t.Parallel()

	counter := filepath.Join(t.TempDir(), "attempts")
	bins := mockbinary.New(t)
	bins.Add("cosign", fmt.Sprintf(`
count=0
if [ -f %[1]q ]; then
	count=$(cat %[1]q)
fi
count=$((count + 1))
printf '%%s' "$count" > %[1]q
if [ "$count" -lt 3 ]; then
	cat <<'EOF' >&2
-----BEGIN OPENSSH PRIVATE KEY-----
NEVER-SHOULD-LEAK-ON-RETRY
-----END OPENSSH PRIVATE KEY-----
Post "https://rekor.sigstore.dev/api/v1/log/entries": giving up after 2 attempt(s): status 500: {"code":500,"message":"unexpected result from transparency log"}
EOF
	exit 1
fi
`, counter))

	a := &cosign.Adapter{
		Bin:        bins.Path("cosign"),
		RetryDelay: time.Millisecond,
	}

	var errOut bytes.Buffer

	err := a.SignBlob(t.Context(), cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, &errOut)
	if err != nil {
		t.Fatalf("SignBlob: %v\nstderr:\n%s", err, errOut.String())
	}

	if runs := len(bins.Invocations("cosign")); runs != 3 {
		t.Fatalf("cosign ran %d times, want 3", runs)
	}

	out := errOut.String()
	if strings.Contains(out, "NEVER-SHOULD-LEAK-ON-RETRY") {
		t.Errorf("secret material leaked across retries:\n%s", out)
	}

	if !strings.Contains(out, "attempt 1/4") || !strings.Contains(out, "attempt 2/4") {
		t.Errorf("expected retry notices for attempts 1/4 and 2/4, got:\n%s", out)
	}
}

func TestSignImage_TransientErrorExhaustedReturnsExitError(t *testing.T) {
	t.Parallel()

	bins := mockbinary.New(t)
	bins.Add("cosign", `printf '%s\n' 'Post "https://rekor.sigstore.dev/api/v1/log/entries": giving up after 2 attempt(s): status 500: {"code":500,"message":"unexpected result from transparency log"}' >&2; exit 23`)

	a := &cosign.Adapter{
		Bin:           bins.Path("cosign"),
		RetryAttempts: 3,
		RetryDelay:    time.Millisecond,
	}

	var errOut bytes.Buffer

	err := a.SignImage(t.Context(), cosign.SignImageInput{
		ImageRef: testImageDigest,
		Keyless:  true,
	}, &errOut)
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}

	if runs := len(bins.Invocations("cosign")); runs != 3 {
		t.Fatalf("cosign ran %d times, want 3", runs)
	}

	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		t.Fatalf("expected wrapped *exec.ExitError, got %T: %v", err, err)
	}

	if exitErr.ExitCode() != 23 {
		t.Errorf("exit code = %d, want 23", exitErr.ExitCode())
	}

	if !strings.Contains(errOut.String(), "attempt 1/3") || !strings.Contains(errOut.String(), "attempt 2/3") {
		t.Errorf("expected retry notices in errOut, got:\n%s", errOut.String())
	}

	if strings.Contains(errOut.String(), "attempt 3/3") {
		t.Errorf("final failed attempt must not log a retry notice:\n%s", errOut.String())
	}
}

func TestSignBlob_TransientAndPermanentClassification(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		stderr    string
		wantRetry bool
	}{
		{"status 500", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 500: internal error`, true},
		{"status 502", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 502: bad gateway`, true},
		{"status 503", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 503: service unavailable`, true},
		{"status 504", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 504: gateway timeout`, true},
		{"status 429", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 429: too many requests`, true},
		{"unexpected result from transparency log", `{"message":"unexpected result from transparency log"}`, true},
		{"connection reset by peer", `read tcp 10.0.0.1:4321->34.117.1.1:443: read: connection reset by peer`, true},
		{"i/o timeout", `dial tcp 34.117.1.1:443: i/o timeout`, true},
		{"EOF", `Post "https://rekor.sigstore.dev/api/v1/log/entries": EOF`, true},
		{"TLS handshake timeout", `net/http: TLS handshake timeout`, true},
		{"temporary failure in name resolution", `dial tcp: lookup rekor.sigstore.dev: temporary failure in name resolution`, true},
		{"permanent 400", `Post "https://rekor.sigstore.dev/api/v1/log/entries": status 400: bad request`, false},
		{"permanent 401", `Post "https://fulcio.sigstore.dev/api/v2/signingCert": status 401: unauthorized`, false},
		{"permanent 403", `Post "https://fulcio.sigstore.dev/api/v2/signingCert": status 403: forbidden`, false},
		{"permanent 404", `Get "https://ghcr.io/v2/org/app/manifests/sha256:abc": status 404: not found`, false},
		{"permanent bad key", `Error: signing: decrypting key: bad password`, false},
		{"permanent OIDC auth", `Error: getting OIDC token: audience not allowed`, false},
		{"permanent missing artifact", `Error: open missing.tgz: no such file or directory`, false},
		{"permanent usage error", `Error: unknown flag: --bogus`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			state := filepath.Join(t.TempDir(), "failed-once")
			bins := mockbinary.New(t)
			bins.Add("cosign", fmt.Sprintf("if [ ! -e %[1]q ]; then : > %[1]q; printf '%%s\\n' %[2]q >&2; exit 1; fi", state, tc.stderr))

			a := &cosign.Adapter{
				Bin:           bins.Path("cosign"),
				RetryAttempts: 3,
				RetryDelay:    time.Millisecond,
			}

			err := a.SignBlob(t.Context(), cosign.SignBlobInput{
				Artifact:   "app.tgz",
				BundlePath: "app.tgz.bundle",
				Keyless:    true,
			}, nil)

			if tc.wantRetry {
				if err != nil {
					t.Fatalf("expected transient error to succeed on retry, got %v", err)
				}

				if runs := len(bins.Invocations("cosign")); runs != 2 {
					t.Fatalf("cosign ran %d times, want 2", runs)
				}

				return
			}

			if err == nil {
				t.Fatal("expected permanent error to fail immediately")
			}

			if runs := len(bins.Invocations("cosign")); runs != 1 {
				t.Fatalf("permanent error must not retry: cosign ran %d times, want 1", runs)
			}
		})
	}
}

func TestSignBlob_ContextCancellationStopsRetriesImmediately(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	bins := mockbinary.New(t)
	bins.Add("cosign", `printf '%s\n' 'status 500: unexpected result from transparency log' >&2; exit 1`)

	a := &cosign.Adapter{
		Bin:           bins.Path("cosign"),
		RetryAttempts: 4,
		RetryDelay:    time.Minute,
	}

	errOut := &cancelOnWrite{cancel: cancel}
	start := time.Now()

	err := a.SignBlob(ctx, cosign.SignBlobInput{
		Artifact:   "app.tgz",
		BundlePath: "app.tgz.bundle",
		Keyless:    true,
	}, errOut)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %s, expected immediate stop", elapsed)
	}

	if runs := len(bins.Invocations("cosign")); runs != 1 {
		t.Fatalf("cosign ran %d times, want 1", runs)
	}
}

type cancelOnWrite struct {
	cancel context.CancelFunc
}

func (c *cancelOnWrite) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("retrying in")) {
		c.cancel()
	}

	return len(p), nil
}
