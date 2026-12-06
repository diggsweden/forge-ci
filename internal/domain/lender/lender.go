// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package lender is the port through which a job asks for an ephemeral
// runner.
//
// A lender supplies a machine the installation's own runner pool cannot: a
// Linux machine that permits user namespaces, which a pool sharing its
// kernel between tenants denies and rootless Buildah and Podman need, or a
// macOS machine, which a Linux pool cannot be. It starts one runner,
// registered to the orchestrating forge for exactly one job, with the
// labels the waiting job requires. Which machine, and how it is started, is
// the adapter's business; the request names only the platform and how long
// the runner waits for its job.
package lender

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// Platform is the os/arch of the machine a lent runner runs on.
type Platform struct {
	OS   string
	Arch string
}

// The platforms a runner can be lent for: the Linux architectures the layer
// builds and publishes its binary for, and Apple Silicon macOS.
var (
	LinuxAMD64  = Platform{OS: "linux", Arch: "amd64"}
	LinuxARM64  = Platform{OS: "linux", Arch: "arm64"}
	DarwinARM64 = Platform{OS: "darwin", Arch: "arm64"}
)

var platforms = []Platform{LinuxAMD64, LinuxARM64, DarwinARM64}

// String spells the platform as os/arch.
func (p Platform) String() string {
	return p.OS + "/" + p.Arch
}

// IsLinux reports a Linux platform. Its request reaches the lender as the
// bare architecture, which every lender repository accepts.
func (p Platform) IsLinux() bool {
	return p.OS == LinuxAMD64.OS
}

// ParsePlatform accepts the platforms a runner can be lent for.
func ParsePlatform(raw string) (Platform, error) {
	for _, p := range platforms {
		if raw == p.String() {
			return p, nil
		}
	}

	return Platform{}, fmt.Errorf("runner platform must be one of %s, got %q: %w", platformList(), raw, errs.ErrUsage)
}

// ParseLinuxArch accepts the bare architecture of a Linux runner, the form
// requests took before they named a platform.
func ParseLinuxArch(raw string) (Platform, error) {
	switch raw {
	case LinuxAMD64.Arch, LinuxARM64.Arch:
		return Platform{OS: LinuxAMD64.OS, Arch: raw}, nil
	default:
		return Platform{}, fmt.Errorf("runner architecture must be amd64 or arm64, got %q: %w", raw, errs.ErrUsage)
	}
}

func platformList() string {
	names := make([]string, 0, len(platforms))
	for _, p := range platforms {
		names = append(names, p.String())
	}

	return strings.Join(names, ", ")
}

// Request is one ephemeral runner.
type Request struct {
	// Platform is the runner's machine; the lender picks its machine by it.
	Platform Platform
	// TTL bounds how long the runner waits for a job before it gives up and
	// the machine is released.
	TTL time.Duration
}

// Lender starts one ephemeral runner for the orchestrating forge. It
// returns once the request is accepted; the runner registers on its own and
// the forge hands it the waiting job.
type Lender interface {
	Request(ctx context.Context, req Request) (Dispatch, error)
}

// Dispatch identifies the lender run when the provider returns it. This is
// evidence of dispatch acceptance, not registration or job assignment.
type Dispatch struct {
	RunID int64
}
