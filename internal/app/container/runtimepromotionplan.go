// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/cliio"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
)

func runtimePromotionDestinations(in RuntimePublicationPromoteInput, branch string) ([]string, bool, error) {
	if in.PlanPath == "" || in.Target == "" {
		return nil, false, fmt.Errorf("runtime promotion requires plan and target together: %w", errs.ErrUsage)
	}

	if in.PublicationRef == "" {
		if in.AliasPolicy != "" {
			return nil, false, fmt.Errorf("runtime promotion with --alias-policy requires --publication-ref from the trusted event: %w", errs.ErrUsage)
		}

		in.PublicationRef = "refs/heads/" + branch
	}

	body, err := cliio.ReadRegularFile(in.PlanPath)
	if err != nil {
		return nil, false, err
	}

	plan, err := pipeline.ReadRuntimeImagesPlan(body, in.Target, in.Manifest.ImageRepository, strings.TrimPrefix(in.Manifest.TagName, "staging-"), in.Manifest.SourceSHA)
	if err != nil {
		return nil, false, err
	}

	var wire pipeline.RuntimeImagesPlan
	if err = json.Unmarshal(body, &wire); err != nil {
		return nil, false, err
	}

	// ReadRuntimeImagesPlan has already regenerated every tag from the wire
	// policy. Only the caller may authorize the event that selected those tags.
	if !runtimePolicyMatchesCaller(wire.Runtime, branch, in) {
		return nil, false, fmt.Errorf("runtime promotion plan differs from trusted publication policy: %w", errs.ErrValidation)
	}

	if len(plan.Images) != 1 || plan.Images[0].Name != in.Manifest.Name || !slices.Equal(strings.Fields(plan.Images[0].Archs), in.Manifest.Archs) {
		return nil, false, fmt.Errorf("runtime promotion plan differs from expected image and native architectures: %w", errs.ErrValidation)
	}

	checkBranchHead := in.PublicationRef == "refs/heads/"+branch

	for _, publication := range wire.Publications {
		if publication.Target != in.Target {
			continue
		}

		var refs []string
		for _, tag := range publication.PromotionTags {
			refs = append(refs, publication.Repository+":"+tag)
		}

		return refs, checkBranchHead, nil
	}

	return nil, false, fmt.Errorf("runtime promotion target is absent: %w", errs.ErrValidation)
}

func runtimePolicyMatchesCaller(policy pipeline.RuntimeImagesInput, branch string, in RuntimePublicationPromoteInput) bool {
	policyBranch, err := domaincontainer.RuntimePublicationBranch(policy.PublicationBranch)
	if err != nil || policyBranch != branch {
		return false
	}

	// The default Forgejo contract authorizes only the branch's full SHA,
	// even when additional alias inputs agree with the downloaded plan.
	if in.AliasPolicy == "" && (policy.Ref != "refs/heads/"+branch || policy.ReleaseTag != "" ||
		policy.Weekly || policy.Channel != "" || policy.BuildStamp != "") {
		return false
	}

	return policy.AliasPolicy == in.AliasPolicy && policy.Ref == in.PublicationRef &&
		policy.ReleaseTag == in.ReleaseTag && policy.Weekly == in.Weekly &&
		policy.Channel == in.Channel && policy.BuildStamp == in.BuildStamp
}
