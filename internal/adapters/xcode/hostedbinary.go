// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package xcode

import (
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/build"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// HostedBinaryReceipt binds the inspected executable to its source and authorized plan.
type HostedBinaryReceipt struct {
	PlanSHA256   string `json:"plan_sha256"`
	SourceCommit string `json:"source_commit"`
	Target       string `json:"target"`
	Bytes        int    `json:"bytes"`
	SHA256       string `json:"binary_sha256"`
	Minimum      string `json:"binary_minimum_macos"`
}

// VerifyHostedBinary reads, but never executes, a returned executable. It
// checks the native format and any reproducibility expectation in the plan.
// This does not establish who built the file; that requires provenance.
func VerifyHostedBinary(ctx context.Context, planPath, expectedSHA, executable string) (HostedBinaryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return HostedBinaryReceipt{}, err
	}

	planBytes, err := readHostedInput(planPath, 16<<10)
	if err != nil {
		return HostedBinaryReceipt{}, fmt.Errorf("read build plan: %w", err)
	}

	plan, err := build.VerifyHostedMacOSPlan(planBytes, expectedSHA)
	if err != nil {
		return HostedBinaryReceipt{}, err
	}

	return verifyHostedBinaryAgainstPlan(ctx, plan, expectedSHA, executable)
}

func verifyHostedBinaryAgainstPlan(ctx context.Context, plan build.HostedMacOSPlan, expectedSHA, executable string) (HostedBinaryReceipt, error) {
	body, err := readHostedInput(executable, 128<<20)
	if err != nil {
		return HostedBinaryReceipt{}, fmt.Errorf("read returned binary: %w", err)
	}

	return VerifyHostedBinaryBytes(ctx, plan, expectedSHA, body)
}

// VerifyHostedBinaryBytes checks the same bytes the caller will stage, without
// reopening an input file. The caller must supply a verified plan.
func VerifyHostedBinaryBytes(ctx context.Context, plan build.HostedMacOSPlan, expectedSHA string, body []byte) (HostedBinaryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return HostedBinaryReceipt{}, err
	}

	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	if expected := plan.Request.ExpectedSHA256; expected != "" && expected != digest {
		return HostedBinaryReceipt{}, fmt.Errorf("unsigned binary SHA-256 does not match the independently expected value: %w", errs.ErrValidation)
	}

	minimum, err := hostedMachOMinimum(body, plan.Request.Target)
	if err != nil {
		return HostedBinaryReceipt{}, err
	}

	major, minor, _ := strings.Cut(plan.Request.MacOSMinimum, ".")
	maxMajor, majorErr := strconv.ParseUint(major, 10, 16)

	maxMinor, minorErr := strconv.ParseUint(minor, 10, 8)
	if majorErr != nil || minorErr != nil || uint64(minimum) > maxMajor<<16|maxMinor<<8 {
		return HostedBinaryReceipt{}, fmt.Errorf("binary requires a newer macOS than the planned minimum %s: %w", plan.Request.MacOSMinimum, errs.ErrValidation)
	}

	return HostedBinaryReceipt{PlanSHA256: expectedSHA, SourceCommit: plan.Request.SourceCommit, Target: plan.Request.Target,
		Bytes: len(body), SHA256: digest, Minimum: fmt.Sprintf("%d.%d.%d", minimum>>16, minimum>>8&0xff, minimum&0xff)}, nil
}

// Read the bounded command table only. Both modern and legacy macOS
// deployment commands are used by real native Rust and Go linkers.
func hostedMachOMinimum(body []byte, target string) (uint32, error) {
	reject := func() (uint32, error) {
		return 0, fmt.Errorf("expected a thin %s Mach-O executable with one macOS deployment target: %w", target, errs.ErrValidation)
	}

	var cpu macho.Cpu

	switch target {
	case "darwin/arm64":
		cpu = macho.CpuArm64
	case "darwin/amd64":
		cpu = macho.CpuAmd64
	default:
		return reject()
	}

	u32 := binary.LittleEndian.Uint32
	if len(body) < 32 || u32(body) != macho.Magic64 || macho.Cpu(u32(body[4:])) != cpu || macho.Type(u32(body[12:])) != macho.TypeExec {
		return reject()
	}

	count, size := u32(body[16:]), u32(body[20:])
	if count == 0 || count > 4096 || size > 1<<20 || int(size) > len(body)-32 {
		return reject()
	}

	return deploymentMinimum(body[32:32+int(size)], count, reject)
}
func deploymentMinimum(commands []byte, count uint32, reject func() (uint32, error)) (uint32, error) {
	u32 := binary.LittleEndian.Uint32

	var minimum uint32

	for range count {
		if len(commands) < 8 {
			return reject()
		}

		kind, length := u32(commands), u32(commands[4:])
		if length < 8 || length%8 != 0 || int(length) > len(commands) {
			return reject()
		}

		value, ok := loadMinimum(kind, commands[:length])
		if !ok || (minimum != 0 && value != 0) {
			return reject()
		}

		if value != 0 {
			minimum = value
		}

		commands = commands[int(length):]
	}

	if len(commands) != 0 || minimum == 0 {
		return reject()
	}

	return minimum, nil
}

func loadMinimum(kind uint32, command []byte) (uint32, bool) {
	length := len(command)
	u32 := binary.LittleEndian.Uint32

	switch kind {
	case 0x24: // LC_VERSION_MIN_MACOSX
		if length != 16 || u32(command[8:]) == 0 {
			return 0, false
		}

		return u32(command[8:]), true
	case 0x32: // LC_BUILD_VERSION
		if length < 24 || u32(command[8:]) != 1 || u32(command[12:]) == 0 || uint64(u32(command[20:])) != uint64((length-24)/8) {
			return 0, false
		}

		return u32(command[12:]), true
	}

	return 0, true
}
