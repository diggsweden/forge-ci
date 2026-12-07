// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"regexp"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// HostedToolchainLock pins the versions and digests required by a hosted build.
type HostedToolchainLock struct {
	Schema       string `json:"schema"`
	Recipe       string `json:"recipe"`
	Target       string `json:"target"`
	Version      string `json:"toolchain_version"`
	XcodeBuild   string `json:"xcode_build"`
	SDKVersion   string `json:"sdk_version"`
	SDKBuild     string `json:"sdk_build"`
	CompilerHash string `json:"compiler_sha256"`
	CargoHash    string `json:"cargo_sha256,omitempty"`
}

var hostedSDKVersion = regexp.MustCompile(`^[1-9][0-9]?\.[0-9]{1,2}(?:\.[0-9]{1,2})?$`)

// VerifyHostedToolchainLock binds the received lock bytes to the verified plan.
func VerifyHostedToolchainLock(body []byte, plan HostedMacOSPlan) (HostedToolchainLock, error) {
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	if digest != plan.Request.ToolchainLockSHA256 {
		return HostedToolchainLock{}, fmt.Errorf("toolchain lock SHA-256 mismatch: %w", errs.ErrValidation)
	}

	var lock HostedToolchainLock

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&lock); err != nil || !json.Valid(body) || lock.Schema != "forge-ci.hosted-toolchain.v1" ||
		lock.Recipe != plan.Request.Recipe || lock.Target != plan.Request.Target || lock.Version != plan.Request.ToolchainVersion ||
		lock.XcodeBuild != plan.Request.XcodeBuild || !hostedSDKVersion.MatchString(lock.SDKVersion) || !hostedXcodeBuild.MatchString(lock.SDKBuild) ||
		!domaincontainer.ValidSHA256Hex(lock.CompilerHash) || (lock.CargoHash != "" && (lock.Recipe != "rust" || !domaincontainer.ValidSHA256Hex(lock.CargoHash))) {
		return HostedToolchainLock{}, fmt.Errorf("toolchain lock does not describe the planned compiler, Xcode and SDK: %w", errs.ErrValidation)
	}

	return lock, nil
}

// HostedToolchainObservation records the compiler and SDK observed on a worker.
type HostedToolchainObservation struct {
	Platform     string `json:"platform"`
	Compiler     string `json:"compiler_version"`
	CompilerHash string `json:"compiler_sha256"`
	Xcode        string `json:"xcode"`
	SDKVersion   string `json:"sdk_version"`
	SDKBuild     string `json:"sdk_build"`
}

// CheckHostedToolchain compares worker observations with the authorized lock.
func CheckHostedToolchain(lock HostedToolchainLock, observed HostedToolchainObservation) error {
	if observed.Platform != lock.Target {
		return fmt.Errorf("runner is not native %s: %w", lock.Target, errs.ErrValidation)
	}

	if err := checkCompilerVersion(lock, observed.Compiler); err != nil {
		return err
	}

	if observed.CompilerHash != lock.CompilerHash {
		return fmt.Errorf("installed compiler SHA-256 does not match the lock: %w", errs.ErrValidation)
	}

	xcode := strings.Split(observed.Xcode, "\n")
	if len(xcode) != 2 || !strings.HasPrefix(xcode[0], "Xcode ") || xcode[1] != "Build version "+lock.XcodeBuild {
		return fmt.Errorf("installed Xcode build does not match the lock: %w", errs.ErrValidation)
	}

	if observed.SDKVersion != lock.SDKVersion || observed.SDKBuild != lock.SDKBuild {
		return fmt.Errorf("installed macOS SDK does not match the lock: %w", errs.ErrValidation)
	}

	return nil
}

func checkCompilerVersion(lock HostedToolchainLock, compiler string) error {
	if lock.Recipe == "go" {
		if compiler != "go version go"+lock.Version+" "+lock.Target {
			return fmt.Errorf("installed Go version or host architecture does not match the lock: %w", errs.ErrValidation)
		}

		return nil
	}

	triple := CargoTargetTriple(lock.Target)

	var release, host string

	for line := range strings.SplitSeq(compiler, "\n") {
		if value, ok := strings.CutPrefix(line, "release: "); ok {
			release = value
		}

		if value, ok := strings.CutPrefix(line, "host: "); ok {
			host = value
		}
	}

	if release != lock.Version || host != triple {
		return fmt.Errorf("installed Rust version or host architecture does not match the lock: %w", errs.ErrValidation)
	}

	return nil
}
