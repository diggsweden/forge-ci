// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package snapshotimage

import (
	"fmt"
	"strings"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const maxSnapshotNamespaceLen = 48

// ValidatePublisherInput holds the caller inputs checked against a frozen
// snapshot plan before any image or file build starts.
type ValidatePublisherInput struct {
	PlanPath        string
	RegistryUser    string
	PasswordPresent bool
	PublishFiles    bool
	NamespaceLength int
}

// ValidatePublisher refuses a snapshot plan that schedules container images
// without registry credentials, or file outputs whose artifact namespace
// exceeds the 48-character Forgejo artifact name budget.
func ValidatePublisher(in ValidatePublisherInput) error {
	plan, err := ReadPlan(in.PlanPath)
	if err != nil {
		return err
	}

	if len(plan.Images) > 0 {
		if strings.TrimSpace(in.RegistryUser) == "" {
			return fmt.Errorf("snapshot plans %d image(s) and registry-username is empty; name the registry account or set publish-containers to false: %w", len(plan.Images), errs.ErrValidation)
		}

		if !in.PasswordPresent {
			return fmt.Errorf("snapshot plans %d image(s) and SNAPSHOT_REGISTRY_PASSWORD is not set; pass it or set publish-containers to false: %w", len(plan.Images), errs.ErrValidation)
		}
	}

	if in.PublishFiles && in.NamespaceLength > maxSnapshotNamespaceLen {
		return fmt.Errorf("artifact-name is %d characters (max %d for snapshot file outputs): %w", in.NamespaceLength, maxSnapshotNamespaceLen, errs.ErrValidation)
	}

	return nil
}
