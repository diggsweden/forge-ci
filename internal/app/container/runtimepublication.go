// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/diggsweden/forge-ci/internal/cliio"
	"github.com/diggsweden/forge-ci/internal/domain/ci"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
)

// RuntimePublicationInput binds a product roster file to source and CI coordinates.
type RuntimePublicationInput struct {
	RosterFile, PlatformMatrix, Platforms, Namespace, SourceSHA, CheckedOutSHA, RunID, Ref string
	PublicationBranch, AliasPolicy, ReleaseTag, Channel, BuildStamp                        string
	Weekly                                                                                 bool
	PlanOutput                                                                             string
}

// PlanRuntimePublication owns bounded source reads, strict decoding and output
// publication. It reaches no provider or registry and builds no executable.
func PlanRuntimePublication(ctx context.Context, sink ci.OutputSink, in RuntimePublicationInput) error {
	plan, err := loadRuntimePublicationPlan(ctx, in)
	if err != nil {
		return err
	}

	// A build's row holds its target and architecture alone, all its job
	// reads: Forgejo appends a row's values to its job's name.
	type buildRow struct {
		Target string `json:"target"`
		Arch   string `json:"arch"`
	}

	buildRows := make([]buildRow, 0, len(plan.Builds))
	for _, build := range plan.Builds {
		buildRows = append(buildRows, buildRow{Target: build.Target, Arch: build.Arch})
	}

	builds, err := json.Marshal(pipeline.Matrix[buildRow]{Include: buildRows})
	if err != nil {
		return err
	}

	// An image's row holds its target alone, which names the image's job
	// once: the name would repeat it and the architectures, a list, would
	// read as a Go slice. The job reads both from images-by-target.
	type imageRow struct {
		Target string `json:"target"`
	}

	rows := make([]imageRow, 0, len(plan.Images))
	byTarget := make(map[string]domaincontainer.RuntimeImage, len(plan.Images))

	for _, image := range plan.Images {
		rows = append(rows, imageRow{Target: image.Target})
		byTarget[image.Target] = image
	}

	imagesJSON, err := json.Marshal(pipeline.Matrix[imageRow]{Include: rows})
	if err != nil {
		return err
	}

	imagesByTarget, err := json.Marshal(byTarget)
	if err != nil {
		return err
	}

	if err := writeRuntimePlan(ctx, plan, in.PlanOutput); err != nil {
		return err
	}

	for _, output := range []struct{ key, value string }{
		{"build-matrix", string(builds)}, {"image-matrix", string(imagesJSON)}, {"images-by-target", string(imagesByTarget)}, {"candidate-tag", plan.CandidateTag},
	} {
		if err := sink.Set(ctx, output.key, output.value); err != nil {
			return err
		}
	}

	return nil
}

// RuntimeTargetProjection is the planned repository, candidate tag and
// architectures for one admitted runtime target.
type RuntimeTargetProjection struct {
	domaincontainer.RuntimeImage

	Repository string `json:"repository"`
	Tag        string `json:"tag"`
}

// ResolveRuntimeTarget validates the complete roster and returns one admitted
// target projection (optionally narrowed to a single declared architecture).
func ResolveRuntimeTarget(ctx context.Context, in RuntimePublicationInput, target, arch string) (RuntimeTargetProjection, error) {
	plan, err := loadRuntimePublicationPlan(ctx, in)
	if err != nil {
		return RuntimeTargetProjection{}, err
	}

	return projectRuntimeTarget(plan, target, arch)
}

func projectRuntimeTarget(plan pipeline.RuntimeImagesPlan, target, arch string) (RuntimeTargetProjection, error) {
	for _, image := range plan.Images {
		if image.Target != target {
			continue
		}

		if arch != "" {
			if !slices.Contains(image.Archs, arch) {
				return RuntimeTargetProjection{}, fmt.Errorf("runtime target does not select architecture %q: %w", arch, errs.ErrValidation)
			}

			image.Archs = []string{arch}
		}

		return RuntimeTargetProjection{RuntimeImage: image, Repository: plan.Runtime.Namespace + "/" + image.Name, Tag: plan.CandidateTag}, nil
	}

	return RuntimeTargetProjection{}, fmt.Errorf("unknown or unselected runtime target %q: %w", target, errs.ErrValidation)
}

// PlanRuntimeTarget projects one admitted target for build/assembly adapters.
// Nothing is emitted until the full roster passes.
func PlanRuntimeTarget(ctx context.Context, out io.Writer, in RuntimePublicationInput, target, arch string) error {
	plan, err := loadRuntimePublicationPlan(ctx, in)
	if err != nil {
		return err
	}

	projection, err := projectRuntimeTarget(plan, target, arch)
	if err != nil {
		return err
	}

	if err := writeRuntimePlan(ctx, plan, in.PlanOutput); err != nil {
		return err
	}

	return json.NewEncoder(out).Encode(projection)
}

func loadRuntimeRosterAndArchs(ctx context.Context, in RuntimePublicationInput) ([]domaincontainer.RuntimeImage, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	body, err := cliio.ReadRegularFile(in.RosterFile)
	if err != nil {
		return nil, nil, err
	}

	var images []domaincontainer.RuntimeImage
	if err := decodeRuntimeJSON(body, &images); err != nil {
		return nil, nil, err
	}

	if in.PlatformMatrix == "" && in.Platforms != "" {
		raw := strings.Split(in.Platforms, ",")
		archs := make([]string, 0, len(raw))

		for _, entry := range raw {
			trimmed := strings.TrimSpace(entry)

			arch, ok := strings.CutPrefix(trimmed, "linux/")
			if !ok || arch == "" {
				return nil, nil, fmt.Errorf("runtime platform must be linux/<arch>: %w", errs.ErrInvalidConfig)
			}

			archs = append(archs, arch)
		}

		return images, archs, nil
	}

	var platforms []PlatformLeg
	if err := decodeRuntimeJSON([]byte(in.PlatformMatrix), &platforms); err != nil {
		return nil, nil, err
	}

	archs := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		if platform.Platform != "linux/"+platform.Suffix {
			return nil, nil, fmt.Errorf("runtime platform and architecture do not agree: %w", errs.ErrInvalidConfig)
		}

		archs = append(archs, platform.Suffix)
	}

	return images, archs, nil
}

func loadRuntimePublicationPlan(ctx context.Context, in RuntimePublicationInput) (pipeline.RuntimeImagesPlan, error) {
	images, archs, err := loadRuntimeRosterAndArchs(ctx, in)
	if err != nil {
		return pipeline.RuntimeImagesPlan{}, err
	}

	// The default Forgejo adapter publishes only the selected branch's full
	// SHA. Tag events and rolling aliases require an explicit provider policy.
	if in.AliasPolicy == "" &&
		(!strings.HasPrefix(in.Ref, "refs/heads/") || in.ReleaseTag != "" || in.Weekly || in.Channel != "" || in.BuildStamp != "") {
		return pipeline.RuntimeImagesPlan{}, fmt.Errorf("default runtime publication requires a branch without release or channel aliases: %w", errs.ErrValidation)
	}

	return pipeline.PlanRuntimeImages(pipeline.RuntimeImagesInput{
		AliasPolicy: in.AliasPolicy, Images: images, Architectures: archs, Namespace: in.Namespace,
		SourceSHA: in.SourceSHA, CheckedOutSHA: in.CheckedOutSHA, RunID: in.RunID,
		Ref: in.Ref, PublicationBranch: in.PublicationBranch,
		ReleaseTag: in.ReleaseTag, Weekly: in.Weekly, Channel: in.Channel, BuildStamp: in.BuildStamp,
	})
}

func decodeRuntimeJSON(body []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("invalid runtime publication JSON: %w", errs.ErrInvalidConfig)
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("runtime publication JSON must contain exactly one value: %w", errs.ErrInvalidConfig)
	}

	return nil
}

func runtimeSourceManifest(in SignerImageAssembleInput) (SignerImageAssembleInput, string) {
	source := strings.TrimSuffix(in.ServerURL, "/") + "/" + in.Repository
	in.RequiredLabels = append(slices.Clone(in.RequiredLabels),
		"org.opencontainers.image.source="+source,
		"org.opencontainers.image.revision="+in.SourceSHA)

	return in, source
}
