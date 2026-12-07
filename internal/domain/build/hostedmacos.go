// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	domaingit "github.com/diggsweden/forge-ci/internal/domain/git"
	"regexp"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// VerifyHostedMacOSPlan checks the receipt against an independently supplied
// digest and regenerates all commands from the typed request. A receipt is
// data, never an authority to supply shell commands or runner labels.
func VerifyHostedMacOSPlan(body []byte, expected string) (HostedMacOSPlan, error) {
	var receipt HostedMacOSPlanReceipt
	if !domaincontainer.ValidSHA256Hex(expected) || json.Unmarshal(body, &receipt) != nil {
		return HostedMacOSPlan{}, fmt.Errorf("invalid build plan or expected SHA-256: %w", errs.ErrValidation)
	}

	canonical, err := PlanHostedMacOS(receipt.Plan.Request)
	if err != nil || canonical.SHA256 != expected {
		return HostedMacOSPlan{}, fmt.Errorf("build plan does not match the authorized SHA-256: %w", errs.ErrValidation)
	}

	encoded, err := json.Marshal(canonical)

	var compact bytes.Buffer
	if err != nil || json.Compact(&compact, body) != nil || !bytes.Equal(compact.Bytes(), encoded) {
		return HostedMacOSPlan{}, fmt.Errorf("build plan differs from the canonical recipe receipt: %w", errs.ErrValidation)
	}

	return canonical.Plan, nil
}

// HostedMacOSRequest is the closed input set shared by Go and Rust builds.
// The toolchain-lock digest identifies a reviewed file with installation
// inputs and checksums; it is not an assertion that they were installed.
type HostedMacOSRequest struct {
	Recipe              string `json:"recipe"`
	Target              string `json:"target"`
	SourceCommit        string `json:"source_commit"`
	BundleSHA256        string `json:"bundle_sha256"`
	ToolchainVersion    string `json:"toolchain_version"`
	ToolchainLockSHA256 string `json:"toolchain_lock_sha256"`
	XcodeBuild          string `json:"xcode_build"`
	MacOSMinimum        string `json:"macos_minimum"`
	Binary              string `json:"binary"`
	GoPackage           string `json:"go_package,omitempty"`
	CGO                 bool   `json:"cgo"`
	ExpectedSHA256      string `json:"expected_unsigned_binary_sha256,omitempty"`
}

// HostedMacOSPlan is a plan, not provenance or permission to dispatch. Paths
// are relative to the runner's prepared project directory.
type HostedMacOSPlan struct {
	Schema      string             `json:"schema"`
	Request     HostedMacOSRequest `json:"request"`
	Runner      string             `json:"runner"`
	Command     []string           `json:"command"`
	Environment []string           `json:"environment"`
	Output      string             `json:"output"`
}

// HostedMacOSPlanReceipt pairs the canonical build plan with its digest.
type HostedMacOSPlanReceipt struct {
	Plan   HostedMacOSPlan `json:"plan"`
	SHA256 string          `json:"plan_sha256"`
}

var (
	hostedVersion      = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,2})\.(?:0|[1-9][0-9]{0,2})\.(?:0|[1-9][0-9]{0,2})$`)
	hostedMacOSMinimum = regexp.MustCompile(`^[1-9][0-9]?\.(?:0|[1-9][0-9]?)$`)
	hostedXcodeBuild   = regexp.MustCompile(`^[0-9]{2}[A-Z][0-9]{1,6}[a-z]?$`)
	hostedBinary       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	hostedGoPackage    = regexp.MustCompile(`^\./[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*$`)
)

// PlanHostedMacOS derives a fixed native build recipe from reviewed inputs.
func PlanHostedMacOS(in HostedMacOSRequest) (HostedMacOSPlanReceipt, error) {
	if err := in.validateIdentity(); err != nil {
		return HostedMacOSPlanReceipt{}, err
	}

	if in.Recipe == "go" && in.GoPackage == "" {
		in.GoPackage = "."
	}

	plan := HostedMacOSPlan{Schema: "forge-ci.hosted-macos-plan.v1", Request: in,
		Environment: []string{"MACOSX_DEPLOYMENT_TARGET=" + in.MacOSMinimum}}

	triple := CargoTargetTriple(in.Target)

	var arch string

	switch in.Target {
	case "darwin/arm64":
		plan.Runner, arch = "macos-15", "arm64"
	case "darwin/amd64":
		plan.Runner, arch = "macos-15-intel", "amd64"
	default:
		return HostedMacOSPlanReceipt{}, fmt.Errorf("macOS target must be darwin/arm64 or darwin/amd64: %w", errs.ErrUsage)
	}

	switch in.Recipe {
	case "go":
		if !validHostedGoPackage(in.GoPackage) {
			return HostedMacOSPlanReceipt{}, fmt.Errorf("the Go package must be . or a relative package such as ./cmd/app: %w", errs.ErrUsage)
		}

		cgo := "0"
		if in.CGO {
			cgo = "1"
		}

		plan.Output = ".forge-ci-build/" + in.Binary
		plan.Environment = append(plan.Environment, "GOOS=darwin", "GOARCH="+arch, "CGO_ENABLED="+cgo,
			"GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=")
		plan.Command = []string{"go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly", "-o", plan.Output, in.GoPackage}
	case "rust":
		if in.CGO || in.GoPackage != "" {
			return HostedMacOSPlanReceipt{}, fmt.Errorf("the Go package and cgo apply only to the Go recipe: %w", errs.ErrUsage)
		}

		plan.Output = ".forge-ci-build/" + triple + "/release/" + in.Binary
		plan.Command = []string{"cargo", "+" + in.ToolchainVersion, "build", "--release", "--locked", "--target", triple,
			"--target-dir", ".forge-ci-build", "--bin", in.Binary}
	default:
		return HostedMacOSPlanReceipt{}, fmt.Errorf("recipe must be go or rust: %w", errs.ErrUsage)
	}

	body, err := json.Marshal(plan)
	if err != nil {
		return HostedMacOSPlanReceipt{}, fmt.Errorf("encode native macOS build plan: %w", err)
	}

	return HostedMacOSPlanReceipt{Plan: plan, SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}, nil
}

func validHostedGoPackage(name string) bool {
	if name == "." {
		return true
	}

	if len(name) > 256 || !hostedGoPackage.MatchString(name) {
		return false
	}

	for segment := range strings.SplitSeq(name[2:], "/") {
		if segment == "." || segment == ".." || segment == "..." {
			return false
		}
	}

	return !strings.Contains(name, "...")
}

func (in HostedMacOSRequest) validateIdentity() error {
	if !domaingit.ValidCommitSHA(in.SourceCommit) || !domaincontainer.ValidSHA256Hex(in.BundleSHA256) ||
		!domaincontainer.ValidSHA256Hex(in.ToolchainLockSHA256) || (in.ExpectedSHA256 != "" && !domaincontainer.ValidSHA256Hex(in.ExpectedSHA256)) {
		return fmt.Errorf("supply a full source commit and lowercase SHA-256 values for the bundle and toolchain lock (and expected binary, if set): %w", errs.ErrUsage)
	}

	if !hostedVersion.MatchString(in.ToolchainVersion) || !hostedMacOSMinimum.MatchString(in.MacOSMinimum) || !hostedXcodeBuild.MatchString(in.XcodeBuild) || !hostedBinary.MatchString(in.Binary) {
		return fmt.Errorf("supply an exact toolchain patch version, macOS minimum, Xcode build ID and plain binary basename: %w", errs.ErrUsage)
	}

	return nil
}
