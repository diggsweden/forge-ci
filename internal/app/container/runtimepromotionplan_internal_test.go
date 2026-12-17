// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/stretchr/testify/require"
)

func TestRuntimePromotionReAdmitsIndependentAliasAuthority(t *testing.T) {
	for _, mutation := range []string{"", "forged alias", "recomputed channel", "wrong attempt", "wrong architecture"} {
		t.Run(mutation, func(t *testing.T) {
			policy := pipeline.RuntimeImagesInput{Images: []domaincontainer.RuntimeImage{{Target: "go", Name: "runtime-go", Archs: []string{"amd64"}}}, Architectures: []string{"amd64"}, Namespace: "registry.example/acme", SourceSHA: strings.Repeat("a", 40), CheckedOutSHA: strings.Repeat("a", 40), RunID: "123-2", Ref: "refs/heads/main"}
			plan, err := pipeline.PlanRuntimeImages(policy)
			require.NoError(t, err)

			pub := plan.Publications[0]
			in := RuntimePublicationPromoteInput{PlanPath: filepath.Join(t.TempDir(), "plan.json"), Target: "go", Manifest: SignerImageAssembleInput{SourceSHA: policy.SourceSHA, ImageRepository: pub.Repository, TagName: pub.Plan.Images[0].CandidateTag, Name: "runtime-go", Archs: []string{"amd64"}}}

			switch mutation {
			case "forged alias":
				plan.Publications[0].PromotionTags = []string{"latest"}
			case "recomputed channel":
				policy.Channel = "v0.90.0-pre"
				policy.BuildStamp = "20261126-120000"
				plan, err = pipeline.PlanRuntimeImages(policy)
				require.NoError(t, err)
			case "wrong attempt":
				in.Manifest.TagName = "staging-123-1-aaaaaaaaaaaa"
			case "wrong architecture":
				in.Manifest.Archs = []string{"arm64"}
			}

			body, err := json.Marshal(plan)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(in.PlanPath, body, 0o600))

			refs, _, err := runtimePromotionDestinations(in, "main")
			if mutation != "" {
				require.Error(t, err)
				require.Empty(t, refs)

				return
			}

			require.NoError(t, err)
			require.Equal(t, []string{pub.Repository + ":sha-" + policy.SourceSHA}, refs)
		})
	}
}

func TestRuntimePromotionRejectsReplannedEventPolicy(t *testing.T) {
	t.Parallel()

	const (
		branch  = "refs/heads/main"
		request = "refs/tags/release-request/v1.2.3"
		release = "refs/tags/v1.2.3"
	)

	for _, tc := range []struct {
		name   string
		caller RuntimePublicationPromoteInput
		change func(*pipeline.RuntimeImagesInput)
	}{
		{"missing caller ref", RuntimePublicationPromoteInput{AliasPolicy: "github"}, func(p *pipeline.RuntimeImagesInput) { p.Ref = branch }},
		{"branch replaced by request", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: branch}, func(p *pipeline.RuntimeImagesInput) { p.Ref = request }},
		{"different request with identical aliases", RuntimePublicationPromoteInput{AliasPolicy: "gitlab", PublicationRef: request}, func(p *pipeline.RuntimeImagesInput) { p.Ref = request + "-rc.1" }},
		{"request replaced by release", RuntimePublicationPromoteInput{AliasPolicy: "gitlab", PublicationRef: request}, func(p *pipeline.RuntimeImagesInput) { p.Ref, p.ReleaseTag = release, "v1.2.3" }},
		{"unapproved release tag", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: release}, func(p *pipeline.RuntimeImagesInput) { p.ReleaseTag = "v1.2.3" }},
		{"weekly added", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: branch}, func(p *pipeline.RuntimeImagesInput) { p.Weekly = true }},
		{"weekly removed", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: branch, Weekly: true}, func(p *pipeline.RuntimeImagesInput) { p.Weekly = false }},
		{"channel changed", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: branch, Channel: "preview", BuildStamp: "20261126-120000"}, func(p *pipeline.RuntimeImagesInput) { p.Channel = "stable" }},
		{"stamp changed", RuntimePublicationPromoteInput{AliasPolicy: "github", PublicationRef: branch, Channel: "preview", BuildStamp: "20261126-120000"}, func(p *pipeline.RuntimeImagesInput) { p.BuildStamp = "20261127-120000" }},
		{"default cannot authorize tags", RuntimePublicationPromoteInput{PublicationRef: request}, nil},
		{"default cannot authorize weekly", RuntimePublicationPromoteInput{PublicationRef: branch, Weekly: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := tc.caller

			policy := pipeline.RuntimeImagesInput{
				Images:        []domaincontainer.RuntimeImage{{Target: "go", Name: "runtime-go", Archs: []string{"amd64"}}},
				Architectures: []string{"amd64"}, Namespace: "registry.example/acme", RunID: "123-2",
				SourceSHA: strings.Repeat("a", 40), CheckedOutSHA: strings.Repeat("a", 40),
				AliasPolicy: in.AliasPolicy, Ref: in.PublicationRef, ReleaseTag: in.ReleaseTag,
				Weekly: in.Weekly, Channel: in.Channel, BuildStamp: in.BuildStamp,
			}
			if tc.change != nil {
				tc.change(&policy)
			}

			plan, err := pipeline.PlanRuntimeImages(policy)
			require.NoError(t, err)

			pub := plan.Publications[0]
			in.PlanPath, in.Target = filepath.Join(t.TempDir(), "plan.json"), pub.Target
			in.Manifest = SignerImageAssembleInput{
				SourceSHA: policy.SourceSHA, ImageRepository: pub.Repository,
				TagName: pub.Plan.Images[0].CandidateTag, Name: "runtime-go", Archs: policy.Architectures,
			}
			body, err := json.Marshal(plan)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(in.PlanPath, body, 0o600))

			refs, _, err := runtimePromotionDestinations(in, "main")
			require.Empty(t, refs)

			if in.PublicationRef == "" {
				require.ErrorIs(t, err, errs.ErrUsage)
			} else {
				require.ErrorIs(t, err, errs.ErrValidation)
			}
		})
	}
}
