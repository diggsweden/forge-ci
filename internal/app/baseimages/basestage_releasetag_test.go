// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package baseimages_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/app/baseimages"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
)

// The base stage verbs took a release tag that every caller set to the
// placeholder v0.0.0: base tags are content-addressed, so no release tag
// names any part of them. Reading a base plan with no release tag admits
// and refuses exactly the plans the placeholder did, the moving tags and
// the capture checks of each entry included, so the flag goes without
// widening admission.
func TestBaseStagePlans_AdmitTheSameWithoutAReleaseTag(t *testing.T) {
	t.Parallel()

	const repository = "registry.example/org/base"

	id := strings.Repeat("a", 64)
	parent := baseimages.BaseImageParent{Ref: repository + "@sha256:" + strings.Repeat("b", 64), InputID: strings.Repeat("c", 64)}

	plan := func(child bool, defect func(*pipeline.ReleaseImagesPlan)) pipeline.ReleaseImagesPlan {
		image := pipeline.ReleaseImage{Name: "base", Role: "base", ImageKind: "base", Flavor: "go", BaseInputID: id, Scan: true,
			ImageRepository: repository, Archs: "amd64", FinalTagName: id + "-go", CandidateTag: "staging-" + id + "-go"}
		build := pipeline.ReleaseImageBuild{Name: "base", Arch: "amd64", Platform: "linux/amd64", ContainerFile: "Containerfile", Context: ".",
			ImageRepository: repository, FinalTagName: image.FinalTagName, CandidateTag: image.CandidateTag}

		if child {
			lineage, err := json.Marshal(map[string]any{"parent_base": parent})
			if err != nil {
				t.Fatal(err)
			}

			image.ProvenanceJSON = string(lineage)
			build.BuildArgs, build.RegistryInputs = "PARENT="+parent.Ref, map[string]string{"PARENT": parent.Ref}
		}

		planned := pipeline.ReleaseImagesPlan{Images: []pipeline.ReleaseImage{image}, Builds: []pipeline.ReleaseImageBuild{build}}
		if defect != nil {
			defect(&planned)
		}

		return planned
	}

	retag := func(name string) func(*pipeline.ReleaseImagesPlan) {
		return func(p *pipeline.ReleaseImagesPlan) {
			p.Images[0].FinalTagName, p.Images[0].CandidateTag = name, "staging-"+name
			p.Builds[0].FinalTagName, p.Builds[0].CandidateTag = name, "staging-"+name
		}
	}

	cases := map[string]func(*pipeline.ReleaseImagesPlan){
		"admitted":                         nil,
		"moving tag":                       func(p *pipeline.ReleaseImagesPlan) { p.Images[0].MovingTagName = "latest" },
		"final tag of the placeholder tag": retag("v0.0.0"),
		"final tag of a release":           retag("v1.2.3"),
		"release kind":                     func(p *pipeline.ReleaseImagesPlan) { p.Images[0].ImageKind = "release" },
		"no input identity":                func(p *pipeline.ReleaseImagesPlan) { p.Images[0].BaseInputID = "" },
		"bad SBOM provenance":              func(p *pipeline.ReleaseImagesPlan) { p.Images[0].ProvenanceJSON = "{" },
		"base ref":                         func(p *pipeline.ReleaseImagesPlan) { p.Images[0].BaseRef = parent.Ref },
	}

	for name, defect := range cases {
		for _, child := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " root", true: " child"}[child], func(t *testing.T) {
				t.Parallel()

				body, err := json.Marshal(plan(child, defect))
				if err != nil {
					t.Fatal(err)
				}

				type outcome struct{ read, admit error }

				admit := func(releaseTag string) outcome {
					read, err := pipeline.ReadImageBuildPlan(string(body), repository, releaseTag)
					if err != nil {
						return outcome{err, err}
					}

					if child {
						return outcome{nil, baseimages.ValidateChildBasePlan(read, repository, parent)}
					}

					return outcome{nil, baseimages.ValidateRootBasePlan(read, repository)}
				}

				withPlaceholder, withoutTag := admit("v0.0.0"), admit("")
				placeholder, empty := withPlaceholder.admit, withoutTag.admit

				if (placeholder == nil) != (empty == nil) {
					t.Fatalf("v0.0.0 admits: %v; no release tag admits: %v", placeholder, empty)
				}

				if name == "admitted" && empty != nil {
					t.Fatalf("an admitted base plan is refused without a release tag: %v", empty)
				}

				// A release image is refused either way; without a release tag
				// its ledger entry is the first to refuse it.
				if name != "admitted" && !errors.Is(empty, errs.ErrInvalidConfig) && !errors.Is(empty, errs.ErrValidation) &&
					(name != "release kind" || !errors.Is(empty, errs.ErrUsage)) {
					t.Fatalf("a defective base plan is refused as no defect: %v", empty)
				}

				// The capture checks run while the plan is read: what they
				// refuse with the placeholder, they refuse without it. Only a
				// final tag named like the placeholder itself differs there:
				// v0.0.0 gave it moving aliases, refused as the read; without
				// it the base rule refuses the tag, which is no <id>-<flavor>.
				if (withPlaceholder.read == nil) != (withoutTag.read == nil) && name != "final tag of the placeholder tag" {
					t.Fatalf("v0.0.0 reads: %v; no release tag reads: %v", withPlaceholder.read, withoutTag.read)
				}
			})
		}
	}
}
