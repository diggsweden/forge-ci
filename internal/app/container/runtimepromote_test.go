// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/stretchr/testify/require"
)

func runtimePromotionFixture(t *testing.T, in appcontainer.RuntimePublicationSignInput, branch string) appcontainer.RuntimePublicationPromoteInput {
	t.Helper()

	plan, err := pipeline.PlanRuntimeImages(pipeline.RuntimeImagesInput{Images: []domaincontainer.RuntimeImage{{Target: "widget", Name: "widget", Archs: in.Manifest.Archs}}, Architectures: in.Manifest.Archs, Namespace: "registry.example/acme", SourceSHA: in.Manifest.SourceSHA, CheckedOutSHA: in.Manifest.SourceSHA, RunID: "123-1", Ref: "refs/heads/" + branch, PublicationBranch: branch})
	require.NoError(t, err)
	body, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile("plan.json", body, 0o600))

	oldName := in.Manifest.Name
	in.Manifest.Name = plan.Publications[0].Plan.Images[0].Name
	in.Manifest.TagName = plan.Publications[0].Plan.Images[0].CandidateTag
	body, err = os.ReadFile("release-images.json")
	require.NoError(t, err)

	var entries []imageledger.Entry
	require.NoError(t, json.Unmarshal(body, &entries))
	entries[0].Role = in.Manifest.Name
	entries[0].CandidateTag = in.Manifest.ImageRepository + ":" + in.Manifest.TagName
	body, err = json.Marshal(entries)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile("release-images.json", body, 0o600))

	if oldName != in.Manifest.Name {
		require.NoError(t, os.Rename("index-"+oldName+".json", "index-"+in.Manifest.Name+".json"))
	}

	return appcontainer.RuntimePublicationPromoteInput{PlanPath: "plan.json", Target: "widget", Manifest: in.Manifest, PublicKey: "cosign.pub", PublicationBranch: branch}
}

type runtimePromotionRegistry struct {
	*fakeSignerImageTool

	tags      map[string]string
	copies    []string
	copyErr   error
	corrupt   bool
	servedRaw []byte
}

func (r *runtimePromotionRegistry) Manifest(ctx context.Context, ref string) ([]byte, error) {
	if strings.Contains(ref, ":sha-") && r.servedRaw != nil {
		return r.servedRaw, nil
	}

	return r.fakeSignerImageTool.Manifest(ctx, ref)
}

func (r *runtimePromotionRegistry) ResolveDigest(_ context.Context, ref string) (string, error) {
	if digest, ok := r.tags[ref]; ok {
		return digest, nil
	}

	return "", errs.ErrMissingInput
}

func (r *runtimePromotionRegistry) CopyTag(_ context.Context, source, destination string) error {
	r.copies = append(r.copies, source+" -> "+destination)
	if r.copyErr != nil {
		return r.copyErr
	}

	_, digest, _ := strings.Cut(source, "@")
	if r.corrupt {
		digest = "sha256:" + strings.Repeat("f", 64)
	}

	r.tags[destination] = digest

	return nil
}

type runtimeBranchReader func(context.Context, string, string, string) (string, error)

func (f runtimeBranchReader) BranchHead(ctx context.Context, server, repository, branch string) (string, error) {
	return f(ctx, server, repository, branch)
}

func TestRuntimePromotion_VerifiesAllEvidenceBeforeFreshnessAndCopy(t *testing.T) {
	in, image := runtimeSigningFixture(t)
	registry := &runtimePromotionRegistry{fakeSignerImageTool: image, tags: map[string]string{}}
	verifier := &fakeReleaseImageVerifier{}
	source := runtimeBranchReader(func(_ context.Context, server, repository, branch string) (string, error) {
		require.Equal(t, in.Manifest.ServerURL, server)
		require.Equal(t, in.Manifest.Repository, repository)
		require.Equal(t, "master", branch)
		require.Len(t, verifier.requests, 6, "all native signatures and attestations must precede the freshness check")
		require.Empty(t, registry.copies)

		return in.Manifest.SourceSHA, nil
	})
	ref, err := appcontainer.PromoteRuntimePublication(t.Context(), registry, verifier, source, io.Discard,
		runtimePromotionFixture(t, in, "master"))
	require.NoError(t, err)

	final := in.Manifest.ImageRepository + ":sha-" + in.Manifest.SourceSHA
	require.Equal(t, []string{ref + " -> " + final}, registry.copies)
	require.Equal(t, manifestTestDigest(image.raw), registry.tags[final])
}

func TestRuntimePromotion_ExplicitEventAuthority(t *testing.T) {
	const branch = "refs/heads/main"

	for _, tc := range []struct {
		name, alias, ref, release string
		weekly                    bool
		tags                      []string
	}{
		{"weekly channel", "github", branch, "", true, []string{"weekly", "preview", "preview-20261126-120000", "main"}},
		{"request", "github", "refs/tags/release-request/v1.2.3", "", false, []string{"sha-aaaaaaa"}},
		{"release", "github", "refs/tags/v1.2.3", "v1.2.3", false, []string{"v1.2.3", "v1.2", "v1"}},
		{"gitlab branch", "gitlab", branch, "", false, []string{"sha-" + strings.Repeat("a", 64)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sign, image := runtimeSigningFixture(t)
			in := runtimePromotionFixture(t, sign, "main")

			in.AliasPolicy, in.PublicationRef, in.ReleaseTag, in.Weekly = tc.alias, tc.ref, tc.release, tc.weekly
			if tc.weekly {
				in.Channel, in.BuildStamp = "preview", "20261126-120000"
			}

			plan, err := pipeline.PlanRuntimeImages(pipeline.RuntimeImagesInput{
				Images:        []domaincontainer.RuntimeImage{{Target: in.Target, Name: "widget", Archs: in.Manifest.Archs}},
				Architectures: in.Manifest.Archs, Namespace: "registry.example/acme", RunID: "123-1",
				SourceSHA: in.Manifest.SourceSHA, CheckedOutSHA: in.Manifest.SourceSHA,
				AliasPolicy: tc.alias, Ref: tc.ref, ReleaseTag: tc.release, Weekly: tc.weekly,
				Channel: in.Channel, BuildStamp: in.BuildStamp,
			})
			require.NoError(t, err)
			body, err := json.Marshal(plan)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(in.PlanPath, body, 0o600))

			registry := &runtimePromotionRegistry{fakeSignerImageTool: image, tags: map[string]string{}}
			verifier := &fakeReleaseImageVerifier{}
			head := strings.Repeat("b", 64)
			source := runtimeBranchReader(func(_ context.Context, server, repo, name string) (string, error) {
				require.Equal(t, branch, tc.ref, "tag events must not consult the branch")
				require.Equal(t, in.Manifest.ServerURL, server)
				require.Equal(t, in.Manifest.Repository, repo)
				require.Equal(t, "main", name)
				require.Empty(t, registry.copies)

				return head, nil
			})

			if tc.ref == branch {
				_, err = appcontainer.PromoteRuntimePublication(t.Context(), registry, verifier, source, io.Discard, in)
				require.ErrorContains(t, err, "stale runtime publication")
				require.Empty(t, registry.copies)

				head = in.Manifest.SourceSHA
			} else {
				// The same valid tag plan cannot stand in for a branch event.
				caller := in
				caller.PublicationRef, caller.ReleaseTag = branch, ""
				_, err = appcontainer.PromoteRuntimePublication(t.Context(), registry, verifier, source, io.Discard, caller)
				require.ErrorIs(t, err, errs.ErrValidation)
				require.Empty(t, verifier.requests)
				require.Empty(t, registry.copies)
			}

			_, err = appcontainer.PromoteRuntimePublication(t.Context(), registry, verifier, source, io.Discard, in)
			require.NoError(t, err)
			require.Len(t, registry.copies, len(tc.tags))

			for _, tag := range tc.tags {
				require.Equal(t, manifestTestDigest(image.raw), registry.tags[in.Manifest.ImageRepository+":"+tag])
			}
		})
	}
}

func TestRuntimePromotion_RefusesUnsafePublicationAndNeverRetriesCopies(t *testing.T) {
	want := errors.New("publication transport failed")

	for _, failure := range []string{"stale main", "source unavailable", "wrong source", "wrong revision", "signature", "attestation", "changed index", "copy failure", "changed destination", "changed served bytes"} {
		t.Run(failure, func(t *testing.T) {
			in, image := runtimeSigningFixture(t)
			registry := &runtimePromotionRegistry{fakeSignerImageTool: image, tags: map[string]string{}}
			verifier := &fakeReleaseImageVerifier{}

			switch failure {
			case "wrong source":
				for _, labels := range image.labels {
					labels["org.opencontainers.image.source"] = "https://forge.example/acme/other"
				}
			case "wrong revision":
				for _, labels := range image.labels {
					labels["org.opencontainers.image.revision"] = strings.Repeat("b", 64)
				}
			case "signature":
				verifier.verifyErr = want
			case "attestation":
				verifier.attestErr = want
			case "changed index":
				image.raw = []byte(`{"another":"index"}`)
			case "copy failure":
				registry.copyErr = want
			case "changed destination":
				registry.corrupt = true
			case "changed served bytes":
				registry.servedRaw = []byte(`{"changed":"bytes"}`)
			}

			source := runtimeBranchReader(func(context.Context, string, string, string) (string, error) {
				if failure == "source unavailable" {
					return "", want
				}

				if failure == "stale main" {
					return strings.Repeat("b", 40), nil
				}

				return in.Manifest.SourceSHA, nil
			})
			ref, err := appcontainer.PromoteRuntimePublication(t.Context(), registry, verifier, source, io.Discard,
				runtimePromotionFixture(t, in, "main"))
			require.Error(t, err)
			require.Empty(t, ref, "failure cannot report a published pin")

			if failure == "copy failure" || failure == "changed destination" || failure == "changed served bytes" {
				require.Len(t, registry.copies, 1, "an uncertain copy must not be retried")
			} else {
				require.Empty(t, registry.copies)
			}

			if failure == "copy failure" || failure == "source unavailable" || failure == "signature" || failure == "attestation" {
				require.ErrorIs(t, err, want)
			}
		})
	}
}

func TestRuntimePromotion_PreservesTheSourceTagPointerBehavior(t *testing.T) {
	in, image := runtimeSigningFixture(t)
	final := in.Manifest.ImageRepository + ":sha-" + in.Manifest.SourceSHA
	registry := &runtimePromotionRegistry{fakeSignerImageTool: image, tags: map[string]string{final: "sha256:" + strings.Repeat("f", 64)}}
	source := runtimeBranchReader(func(context.Context, string, string, string) (string, error) { return in.Manifest.SourceSHA, nil })
	ref, err := appcontainer.PromoteRuntimePublication(t.Context(), registry, &fakeReleaseImageVerifier{}, source, io.Discard,
		runtimePromotionFixture(t, in, "main"))
	require.NoError(t, err)
	require.NotEmpty(t, ref)
	require.Len(t, registry.copies, 1)
	require.Equal(t, manifestTestDigest(image.raw), registry.tags[final])
}

func (*runtimePromotionRegistry) VersionLabel(context.Context, string) (string, error) {
	return "", nil
}
