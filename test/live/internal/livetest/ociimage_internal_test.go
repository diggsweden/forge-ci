// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"errors"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestValidateForgejoReadinessImage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, os, arch, user, podman string
		valid                        bool
	}{
		{"native rootless Podman", "linux", "amd64", "1000:0", "true", true},
		{"older Buildah archive", "linux", "amd64", "1000:0", "", false},
		{"root user", "linux", "amd64", "0:0", "true", false},
		{"wrong architecture", "linux", "arm64", "1000:0", "true", false},
		{"wrong OS", "windows", "amd64", "1000:0", "true", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			config := &v1.ConfigFile{OS: tc.os, Architecture: tc.arch, Config: v1.Config{
				User: tc.user, Labels: map[string]string{"org.diggsweden.forge-ci.rootless-podman": tc.podman},
			}}

			err := validateForgejoReadinessImage(config)
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, errs.ErrValidation) {
				t.Fatalf("valid=%t, admission error=%v", tc.valid, err)
			}
		})
	}
}
