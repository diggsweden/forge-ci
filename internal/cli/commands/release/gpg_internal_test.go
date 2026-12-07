// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appenforcement "github.com/diggsweden/forge-ci/internal/app/enforcement"
	"github.com/diggsweden/forge-ci/internal/domain/enforcement"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/safeexec"
	"github.com/diggsweden/forge-ci/internal/testutil/isolatedenv"
	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

var errFromCallback = errors.New("callback failed")

// The GPG subcommands run under an ephemeral GNUPGHOME. Three things have
// to hold and none had a test: the keyring home is private (gpg refuses
// one others can read, and a private key is imported into it), the
// callback sees it, and the process environment is put back afterwards —
// this mutates a global, so a leak follows the runner into whatever runs
// next.

// standInAgent puts a gpg-connect-agent on PATH that records the GNUPGHOME it
// was run under and its arguments, one line a call, and returns that record.
// Every test here uses it: the cleanup stops the agent, and the real tool must
// not run against the test's temporary home.
func standInAgent(t *testing.T) func() []string {
	t.Helper()
	testenv.New(t)

	log := filepath.Join(t.TempDir(), "agent-calls")
	mock := mockbinary.New(t)
	mock.OnPath()
	mock.Add("gpg-connect-agent", `printf '%s %s\n' "${GNUPGHOME:-}" "$*" >>'`+log+`'`)

	return func() []string {
		data, err := os.ReadFile(log)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		if err != nil {
			t.Fatal(err)
		}

		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

// gpg starts an agent for the home it works in, and the agent outlives the
// command and holds the unlocked key. The cleanup stops it while GNUPGHOME
// still names the temporary home, whether signing worked, failed, or was
// interrupted, and before the home is removed.
func TestWithEphemeralGNUPGHome_StopsTheAgentOfItsOwnHome(t *testing.T) {
	for name, test := range map[string]struct {
		cancelled bool
		result    error
	}{
		"after signing":            {},
		"after a failed signing":   {result: errFromCallback},
		"after an interrupted one": {cancelled: true, result: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("RUNNER_TEMP", t.TempDir())
			t.Setenv("GNUPGHOME", "/pre-existing/home")

			calls := standInAgent(t)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var home string

			err := withEphemeralGNUPGHome(ctx, func() error {
				home = os.Getenv("GNUPGHOME")

				if test.cancelled {
					cancel()
				}

				return test.result
			})
			if !errors.Is(err, test.result) {
				t.Fatalf("err = %v, want the callback's result %v", err, test.result)
			}

			if got, want := calls(), []string{home + " KILLAGENT /bye"}; len(got) != 1 || got[0] != want[0] {
				t.Fatalf("agent calls = %q, want %q", got, want)
			}

			if _, statErr := os.Stat(home); !os.IsNotExist(statErr) {
				t.Errorf("GNUPGHOME survived the call (stat err = %v)", statErr)
			}
		})
	}
}

func TestWithEphemeralGNUPGHome_PrivateHomeUnderRunnerTemp(t *testing.T) {
	standInAgent(t)

	runnerTemp := t.TempDir()
	t.Setenv("RUNNER_TEMP", runnerTemp)
	t.Setenv("GNUPGHOME", "/pre-existing/home")

	var seen string

	err := withEphemeralGNUPGHome(t.Context(), func() error {
		seen = os.Getenv("GNUPGHOME")

		info, statErr := os.Stat(seen)
		if statErr != nil {
			return statErr
		}

		// 0700: gpg refuses a keyring home others can read.
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Errorf("GNUPGHOME mode = %v, want 0700", perm)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Created under the runner temp dir, so it is inside whatever the
	// runner cleans up rather than the shared system temp.
	if !strings.HasPrefix(seen, runnerTemp) {
		t.Errorf("GNUPGHOME %q is not under $RUNNER_TEMP %q", seen, runnerTemp)
	}

	if _, statErr := os.Stat(seen); !os.IsNotExist(statErr) {
		t.Errorf("GNUPGHOME survived the call (stat err = %v)", statErr)
	}

	if got := os.Getenv("GNUPGHOME"); got != "/pre-existing/home" {
		t.Errorf("GNUPGHOME = %q afterwards, want the pre-existing value restored", got)
	}
}

func TestWithEphemeralGNUPGHome_UnsetStaysUnset(t *testing.T) {
	standInAgent(t)
	t.Setenv("RUNNER_TEMP", t.TempDir())
	isolatedenv.Unsetenv(t, "GNUPGHOME")

	if err := withEphemeralGNUPGHome(t.Context(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Restoring must not invent a value where there was none: an empty
	// GNUPGHOME sends gpg to ~/.gnupg, which is the opposite of the
	// isolation this function exists to provide.
	if _, ok := os.LookupEnv("GNUPGHOME"); ok {
		t.Errorf("GNUPGHOME is now set to %q; it was unset before", os.Getenv("GNUPGHOME"))
	}
}

func TestWithEphemeralGNUPGHome_CleansUpAfterAFailedCallback(t *testing.T) {
	standInAgent(t)

	runnerTemp := t.TempDir()
	t.Setenv("RUNNER_TEMP", runnerTemp)
	t.Setenv("GNUPGHOME", "/pre-existing/home")

	var seen string

	err := withEphemeralGNUPGHome(t.Context(), func() error {
		seen = os.Getenv("GNUPGHOME")

		return errFromCallback
	})
	if !errors.Is(err, errFromCallback) {
		t.Fatalf("err = %v, want the callback's error", err)
	}

	// A failed signing run must not leave a keyring behind.
	if _, statErr := os.Stat(seen); !os.IsNotExist(statErr) {
		t.Errorf("GNUPGHOME survived a failed callback (stat err = %v)", statErr)
	}

	if got := os.Getenv("GNUPGHOME"); got != "/pre-existing/home" {
		t.Errorf("GNUPGHOME = %q after a failure, want the pre-existing value restored", got)
	}

	entries, readErr := os.ReadDir(runnerTemp)
	if readErr != nil {
		t.Fatal(readErr)
	}

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "forge-ci-gnupg-") {
			t.Errorf("left %q behind in the runner temp dir", e.Name())
		}
	}
}

// useSwapState replaces the swap policy gate for one test.
func useSwapState(t *testing.T, state safeexec.SwapState, err error) {
	t.Helper()

	previous := requireNoSwap
	requireNoSwap = func() (safeexec.SwapState, string, error) { return state, "", err }

	t.Cleanup(func() { requireNoSwap = previous })
}

// Swap protection is applied before key loading. Usable swap and unreadable
// swap state are both refused when enforced; the report-only default proceeds
// to the missing key.
func TestGPGSigning_AppliesSwapProtectionBeforeReadingTheKey(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.WriteFile("app.tgz", []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GPG_PRIVATE_KEY", "")
	enforced := appenforcement.WithAdmin(t.Context(), enforcement.Admin{enforcement.SwapProtection: "true"})

	for _, swap := range []struct {
		name    string
		state   safeexec.SwapState
		err     error
		refusal string
	}{
		{"usable swap", safeexec.SwapAbsent, fmt.Errorf("swap is enabled on this runner: %w", errs.ErrInvalidConfig), "swap is enabled on this runner"},
		{"unreadable swap state", safeexec.SwapUndetermined, nil, "swap state could not be determined"},
	} {
		useSwapState(t, swap.state, swap.err)

		for _, command := range []string{
			"sign --method gpg --file app.tgz",
			"sbom-bundle --sign-artifacts --method gpg --project-name app --tag v1.2.3 --sbom-dir .",
		} {
			args := append([]string{New().Name}, strings.Fields(command)...)

			err := New().Run(enforced, args)
			if !errors.Is(err, errs.ErrInvalidConfig) || !strings.Contains(err.Error(), swap.refusal) {
				t.Errorf("%s, %s, enforced: err = %v, want the swap refusal before the key is read", swap.name, command, err)
			}

			err = New().Run(t.Context(), args)
			if !errors.Is(err, errs.ErrPermissionDenied) || strings.Contains(err.Error(), swap.refusal) {
				t.Errorf("%s, %s, reported: err = %v, want the missing key read past the swap check", swap.name, command, err)
			}
		}
	}
}

// A missing fingerprint is refused naming where it comes from, as the key
// and passphrase refusals name theirs.
func TestGPGSignPackages_RefusesAMissingFingerprintNamingItsSources(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GPG_PRIVATE_KEY", "fixture-key")
	t.Setenv("GPG_PASSPHRASE", "fixture-passphrase")
	t.Setenv("GPG_FINGERPRINT", "")

	err := New().Run(t.Context(), []string{New().Name, "gpg", "sign-packages"})
	if !errors.Is(err, errs.ErrUsage) || !strings.Contains(err.Error(), "--fingerprint") || !strings.Contains(err.Error(), "$GPG_FINGERPRINT") {
		t.Fatalf("err = %v, want a usage error naming --fingerprint and $GPG_FINGERPRINT", err)
	}
}
