// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provenance"
	"github.com/stretchr/testify/require"
)

type runtimeHistory struct {
	parents []string
	changed []string
}

func (h runtimeHistory) CommitParents(context.Context, string) ([]string, error) {
	return h.parents, nil
}

func (h runtimeHistory) ChangedPaths(context.Context, string, string) ([]string, error) {
	return h.changed, nil
}

func writeTestRuntimeRoster(t *testing.T) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), "images.json")
	require.NoError(t, os.WriteFile(p, []byte(`[
		{"target":"runtime-base","name":"forge-ci-runtime-base","archs":["amd64","arm64"]},
		{"target":"runtime-go","name":"forge-ci-runtime-go-1.27","archs":["amd64","arm64"]},
		{"target":"android","name":"forge-ci-runtime-android-35","archs":["amd64"]}
	]`), 0o600))

	return p
}

func runtimeReleaseIndex(archs ...string) []byte {
	children := make([]string, 0, len(archs))
	for _, arch := range archs {
		children = append(children, `{"digest":"`+manifestTestDigest([]byte(arch))+`","platform":{"os":"linux","architecture":"`+arch+`"}}`)
	}

	return []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[` + strings.Join(children, ",") + `]}`)
}

func runtimeSourceEnvelope(t *testing.T, sha string, extra ...provenance.Dependency) []byte {
	t.Helper()

	const (
		repository = "https://github.com/diggsweden/forge-ci"
		ref        = "release-request/v0.97.0"
	)

	statement, err := provenance.Build(provenance.Input{
		Subjects:     []provenance.Subject{{Name: "runtime", SHA256: strings.Repeat("a", 64)}},
		BuildType:    provenance.ReleaseBuildType,
		BuilderID:    repository + "/actions/workflows/self-runtime-container.yml",
		SourceURI:    "git+" + repository,
		Ref:          ref,
		InvocationID: repository + "/actions/runs/123",
		StartedOn:    "2026-06-01T12:00:00Z",
		FinishedOn:   "2026-06-01T12:00:00Z",
		ResolvedDeps: append([]provenance.Dependency{provenance.SourceDependency(repository, ref, sha)}, extra...),
	})
	require.NoError(t, err)
	body, err := statement.JSON()
	require.NoError(t, err)
	envelope, err := json.Marshal(map[string][]byte{"payload": body})
	require.NoError(t, err)

	return envelope
}

func TestPromoteRuntimeRelease_MetadataOnlyDiffSucceedsKeyless(t *testing.T) {
	t.Parallel()

	roster := writeTestRuntimeRoster(t)
	raw := runtimeReleaseIndex("arm64", "amd64")
	digest := manifestTestDigest(raw)

	srcSHA := "b5abc8be95e50000000000000000000000000000"
	relSHA := "2e8d94e287335b5cb6c506fd1cdb504dc21ea4f0"

	reg := &runtimePromotionRegistry{
		fakeSignerImageTool: &fakeSignerImageTool{raw: raw},
		tags: map[string]string{
			"ghcr.io/diggsweden/forge-ci-runtime-base:sha-b5abc8b": digest,
		},
	}
	verifier := &fakeReleaseImageVerifier{payload: runtimeSourceEnvelope(t, srcSHA)}

	history := runtimeHistory{parents: []string{srcSHA}, changed: []string{"CHANGELOG.md"}}

	refs, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, verifier, history, io.Discard, appcontainer.RuntimeReleasePromoteInput{
		RosterFile:                   roster,
		Target:                       "runtime-base",
		Namespace:                    "ghcr.io/diggsweden",
		SourceSHA:                    srcSHA,
		ReleaseSHA:                   relSHA,
		ReleaseTag:                   "v0.97.0",
		AliasPolicy:                  "github",
		Keyless:                      true,
		CertOIDCIssuer:               "https://token.actions.githubusercontent.com",
		CertIdentityRegexp:           "^https://github.com/diggsweden/forge-ci/.github/workflows/self-runtime-container.yml@",
		CertGitHubWorkflowRepository: "diggsweden/forge-ci",
	})
	require.NoError(t, err)
	require.Equal(t, []string{"ghcr.io/diggsweden/forge-ci-runtime-base@" + digest}, refs)
	require.Len(t, verifier.requests, 6, "must verify index signature and provenance plus each child's signature and SBOM")
	require.Contains(t, reg.tags, "ghcr.io/diggsweden/forge-ci-runtime-base:v0.97.0")
	require.Contains(t, reg.tags, "ghcr.io/diggsweden/forge-ci-runtime-base:v0.97")
	require.Contains(t, reg.tags, "ghcr.io/diggsweden/forge-ci-runtime-base:v0")
}

func TestPromoteRuntimeRelease_RequiresVerifiedSourceCommitBeforeWriting(t *testing.T) {
	t.Parallel()

	const sha = "b5abc8be95e50000000000000000000000000000"

	other := sha[:7] + strings.Repeat("f", 33)

	in := appcontainer.RuntimeReleasePromoteInput{
		RosterFile: writeTestRuntimeRoster(t), Namespace: "ghcr.io/diggsweden", Target: "runtime-base",
		SourceSHA: sha, ReleaseSHA: sha, ReleaseTag: "v0.97.0", AliasPolicy: "github", PublicKey: "cosign.pub",
	}
	for _, tc := range []struct {
		name            string
		payload         []byte
		verifyErr, want error
	}{
		{"same short SHA", runtimeSourceEnvelope(t, other), nil, errs.ErrValidation},
		{"unrelated dependency", runtimeSourceEnvelope(t, other, provenance.SourceDependency("https://example.org/other", "main", sha)), nil, errs.ErrValidation},
		{"empty output", nil, nil, errs.ErrMalformedInput},
		{"invalid payload", []byte(`{"payload":"!"}`), nil, errs.ErrMalformedInput},
		{"failed verification with matching output", runtimeSourceEnvelope(t, sha), errs.ErrDependencyUnavailable, errs.ErrDependencyUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw := runtimeReleaseIndex("amd64", "arm64")
			reg := &runtimePromotionRegistry{
				fakeSignerImageTool: &fakeSignerImageTool{raw: raw},
				tags:                map[string]string{"ghcr.io/diggsweden/forge-ci-runtime-base:sha-b5abc8b": manifestTestDigest(raw)},
			}
			verifier := &fakeReleaseImageVerifier{payload: tc.payload, attestOutputErr: tc.verifyErr}
			_, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, verifier, nil, io.Discard, in)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, "SLSA provenance")
			require.Empty(t, reg.copies)
		})
	}
}

func TestPromoteRuntimeRelease_RequiresExactNativeIndexBeforeWriting(t *testing.T) {
	t.Parallel()

	const sha = "b5abc8be95e50000000000000000000000000000"

	roster := writeTestRuntimeRoster(t)
	for _, tc := range []struct {
		name, platforms string
		raw             []byte
		skipVerify      bool
	}{
		{"empty", "", runtimeReleaseIndex(), false},
		{"single manifest", "linux/amd64", []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`), false},
		{"missing arm64", "", runtimeReleaseIndex("amd64"), false},
		{"missing arm64 without signing", "", runtimeReleaseIndex("amd64"), true},
		{"duplicate", "", runtimeReleaseIndex("amd64", "amd64"), false},
		{"unrecognized child", "", runtimeReleaseIndex("amd64", "arm64", "unknown"), false},
		{"unselected child", "linux/amd64", runtimeReleaseIndex("amd64", "arm64"), false},
		{"wrong architecture", "linux/amd64", runtimeReleaseIndex("arm64"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := appcontainer.RuntimeReleasePromoteInput{
				RosterFile: roster, Namespace: "ghcr.io/diggsweden", Target: "runtime-base", Platforms: tc.platforms,
				SourceSHA: sha, ReleaseSHA: sha, ReleaseTag: "v0.97.0", AliasPolicy: "github",
				PublicKey: "cosign.pub", SkipVerify: tc.skipVerify,
			}
			reg := &runtimePromotionRegistry{
				fakeSignerImageTool: &fakeSignerImageTool{raw: tc.raw},
				tags:                map[string]string{"ghcr.io/diggsweden/forge-ci-runtime-base:sha-b5abc8b": manifestTestDigest(tc.raw)},
			}
			verifier := &fakeReleaseImageVerifier{payload: runtimeSourceEnvelope(t, sha)}
			_, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, verifier, nil, io.Discard, in)
			require.ErrorIs(t, err, errs.ErrValidation)
			require.ErrorContains(t, err, "runtime index")
			require.Empty(t, reg.copies)
		})
	}
}

func TestPromoteRuntimeRelease_UsesBuildPlatformSelection(t *testing.T) {
	t.Parallel()

	const sha = "b5abc8be95e50000000000000000000000000000"

	roster := writeTestRuntimeRoster(t)
	for _, tc := range []struct {
		name, platforms, target, arch string
		images                        []string
	}{
		{"roster-only amd64", "", "android", "amd64", []string{"forge-ci-runtime-android-35"}},
		{"narrowed amd64", "linux/amd64", "runtime-base", "amd64", []string{"forge-ci-runtime-base"}},
		{"arm64 excludes android", "linux/arm64", "", "arm64", []string{"forge-ci-runtime-base", "forge-ci-runtime-go-1.27"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := appcontainer.RuntimeReleasePromoteInput{
				RosterFile: roster, Namespace: "ghcr.io/diggsweden", Target: tc.target, Platforms: tc.platforms,
				SourceSHA: sha, ReleaseSHA: sha, ReleaseTag: "v0.97.0", AliasPolicy: "github", PublicKey: "cosign.pub",
			}
			raw := runtimeReleaseIndex(tc.arch)
			reg := &runtimePromotionRegistry{fakeSignerImageTool: &fakeSignerImageTool{raw: raw}, tags: map[string]string{}}

			want := make([]string, 0, len(tc.images))
			for _, name := range tc.images {
				repo := in.Namespace + "/" + name
				reg.tags[repo+":sha-b5abc8b"] = manifestTestDigest(raw)
				want = append(want, repo+"@"+manifestTestDigest(raw))
			}

			verifier := &fakeReleaseImageVerifier{payload: runtimeSourceEnvelope(t, sha)}
			refs, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, verifier, nil, io.Discard, in)
			require.NoError(t, err)
			require.Equal(t, want, refs)
			require.Len(t, verifier.requests, 4*len(want))
		})
	}
}

func TestPromoteRuntimeRelease_ProtectsExactVersionsAcrossRoster(t *testing.T) {
	t.Parallel()

	const (
		sha     = "b5abc8be95e50000000000000000000000000000"
		base    = "ghcr.io/diggsweden/forge-ci-runtime-base"
		goImage = "ghcr.io/diggsweden/forge-ci-runtime-go-1.27"
	)

	raw := runtimeReleaseIndex("arm64")
	digest := manifestTestDigest(raw)
	reg := &runtimePromotionRegistry{
		fakeSignerImageTool: &fakeSignerImageTool{raw: raw},
		tags: map[string]string{
			base + ":sha-b5abc8b":    digest,
			goImage + ":sha-b5abc8b": digest,
			goImage + ":v1.2.3":      "sha256:" + strings.Repeat("a", 64),
		},
	}
	in := appcontainer.RuntimeReleasePromoteInput{
		RosterFile: writeTestRuntimeRoster(t), Namespace: "ghcr.io/diggsweden", Platforms: "linux/arm64",
		SourceSHA: sha, ReleaseSHA: sha, ReleaseTag: "v1.2.3", AliasPolicy: "github", SkipVerify: true,
	}
	_, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, nil, nil, io.Discard, in)
	require.ErrorIs(t, err, errs.ErrValidation)
	require.ErrorContains(t, err, goImage+":v1.2.3")
	require.Empty(t, reg.copies)

	reg.tags[goImage+":v1.2.3"] = digest
	_, err = appcontainer.PromoteRuntimeRelease(t.Context(), reg, nil, nil, io.Discard, in)
	require.NoError(t, err)
	require.NotContains(t, reg.copies, goImage+"@"+digest+" -> "+goImage+":v1.2.3")
	require.Equal(t, digest, reg.tags[base+":v1.2.3"])
	require.Equal(t, digest, reg.tags[goImage+":v1.2"])
}

func TestPromoteRuntimeRelease_ChecksAllSourcesBeforeWriting(t *testing.T) {
	t.Parallel()

	const sha = "b5abc8be95e50000000000000000000000000000"

	raw := runtimeReleaseIndex("amd64", "arm64")
	reg := &runtimePromotionRegistry{
		fakeSignerImageTool: &fakeSignerImageTool{raw: raw},
		tags: map[string]string{
			"ghcr.io/diggsweden/forge-ci-runtime-base:sha-b5abc8b": manifestTestDigest(raw),
		},
	}
	in := appcontainer.RuntimeReleasePromoteInput{
		RosterFile: writeTestRuntimeRoster(t), Namespace: "ghcr.io/diggsweden",
		SourceSHA: sha, ReleaseSHA: sha, ReleaseTag: "v1.2.3", AliasPolicy: "github", SkipVerify: true,
	}
	_, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, nil, nil, io.Discard, in)
	require.ErrorIs(t, err, errs.ErrMissingInput)
	require.ErrorContains(t, err, "forge-ci-runtime-go-1.27")
	require.Empty(t, reg.copies)

	// The first two pass; the last target declares only amd64.
	reg.tags["ghcr.io/diggsweden/forge-ci-runtime-go-1.27:sha-b5abc8b"] = manifestTestDigest(raw)
	reg.tags["ghcr.io/diggsweden/forge-ci-runtime-android-35:sha-b5abc8b"] = manifestTestDigest(raw)
	_, err = appcontainer.PromoteRuntimeRelease(t.Context(), reg, nil, nil, io.Discard, in)
	require.ErrorIs(t, err, errs.ErrValidation)
	require.ErrorContains(t, err, "forge-ci-runtime-android-35")
	require.Empty(t, reg.copies)

	in.Target = "runtime-base"
	require.NoError(t, os.WriteFile(in.RosterFile, []byte(`[
		{"target":"runtime-base","name":"forge-ci-runtime-base","archs":["amd64"]},
		{"target":"runtime-go","name":"forge-ci-runtime-base","archs":["amd64"]}
	]`), 0o600))
	_, err = appcontainer.PromoteRuntimeRelease(t.Context(), reg, nil, nil, io.Discard, in)
	require.ErrorIs(t, err, errs.ErrInvalidConfig)
	require.Empty(t, reg.copies)
}

func TestPromoteRuntimeRelease_RefusesNonMetadataDiff(t *testing.T) {
	t.Parallel()

	roster := writeTestRuntimeRoster(t)
	raw := []byte(`{"schemaVersion":2}`)
	reg := &runtimePromotionRegistry{fakeSignerImageTool: &fakeSignerImageTool{raw: raw}, tags: map[string]string{}}
	verifier := &fakeReleaseImageVerifier{}

	in := appcontainer.RuntimeReleasePromoteInput{
		RosterFile:  roster,
		Target:      "runtime-base",
		Namespace:   "registry.example/acme",
		SourceSHA:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ReleaseSHA:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ReleaseTag:  "v1.2.3",
		AliasPolicy: "forgejo",
		PublicKey:   "cosign.pub",
	}
	for _, history := range []runtimeHistory{
		{parents: []string{in.SourceSHA}, changed: []string{"CHANGELOG.md", " CHANGELOG.md"}},
		{parents: []string{in.SourceSHA, strings.Repeat("c", 40)}},
		{parents: []string{strings.Repeat("c", 40)}},
		{},
	} {
		_, err := appcontainer.PromoteRuntimeRelease(t.Context(), reg, verifier, history, io.Discard, in)
		require.ErrorIs(t, err, errs.ErrValidation)
		require.Empty(t, reg.copies)
		require.Empty(t, verifier.requests)
	}
}
