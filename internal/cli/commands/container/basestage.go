// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	"github.com/diggsweden/forge-ci/internal/adapters/syft"
	appbaseimages "github.com/diggsweden/forge-ci/internal/app/baseimages"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	appsnapshot "github.com/diggsweden/forge-ci/internal/app/snapshotimage"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cliio"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/imageledger"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
)

const (
	flagParentBaseJSON = "parent-base-json"
	flagStageFlavors   = "stage-flavors"
)

// baseStageCommands are the native base stage verbs, as release-images has
// them. The caller chooses the stage's mode, never the plan: with
// --parent-base-json every verb admits a child stage against that parent,
// without it a root stage. Each verb admits the plan again on its own, and
// the release-images boundary continues to refuse BASE.
func baseStageCommands() []*cli.Command {
	plan := baseStagePlanCmd()
	build := nativeImagesBuildCmd(readBaseStagePlanFile, imageJobFlags("base-images"))
	build.Usage = "build the stage's base images of one architecture to staged layouts, with no registry write"
	build.Description = `Builds a plan admitted by base-images plan with the native builder. A root
stage builds from no parent. A child stage requires --inputs-dir from
base-images fetch-inputs: no registry fetch credentials or parent
authentication run in the builder. Buildah imports the verified parent layout
into its store, kaniko reads it from its base-image cache.`

	fetch, publish := baseStageFetchCmd(), baseStagePublishCmd()
	for _, command := range []*cli.Command{plan, build, publish} {
		command.Flags = append(command.Flags, parentBaseStageFlag(false))
	}

	for _, command := range []*cli.Command{plan, fetch, build, publish} {
		command.Flags = append(command.Flags, stageFlavorsFlag())
	}

	return []*cli.Command{plan, fetch, build, publish}
}

// stageFlavorsFlag names the flavors a caller's policy gives the stage. The
// plan comes from the project's own planner, so a caller that names the stage
// itself holds every verb's plan to exactly those flavors.
func stageFlavorsFlag() cli.Flag {
	return &cli.StringFlag{Name: flagStageFlavors, Usage: "the stage's flavors, separated by commas; a plan with another set of flavors is refused"}
}

// parentBaseStageFlag is the caller's parent assertion, which makes a stage
// a child stage.
func parentBaseStageFlag(required bool) cli.Flag {
	return &cli.StringFlag{Name: flagParentBaseJSON, Required: required, Usage: "explicit caller-verified immediate parent as {ref: digest-pinned-ref, input_id: opaque-sha256-ID}, not producer authentication; " +
		"given, the stage is a child stage of it, left out, a root stage; an empty value is refused"}
}

func parentBaseProjectionFlag() cli.Flag {
	return &cli.StringFlag{Name: flagParentBaseJSON, Usage: "explicit caller-verified immediate parent as {ref: digest-pinned-ref, input_id: opaque-sha256-ID}; not producer authentication"}
}

// requireStageFlavors refuses a plan whose flavors are not exactly the ones
// the caller named, when it named any.
func requireStageFlavors(plan pipeline.ReleaseImagesPlan, named string) error {
	if named == "" {
		return nil
	}

	want := strings.Split(named, ",")
	slices.Sort(want)

	got := make([]string, 0, len(plan.Images))
	for _, image := range plan.Images {
		got = append(got, image.Flavor)
	}

	slices.Sort(got)

	if !slices.Equal(got, want) {
		return fmt.Errorf("the plan's flavors are %q and the stage's are %q; a stage's plan holds exactly its flavors: %w", got, want, errs.ErrInvalidConfig)
	}

	return nil
}

// baseStageParent is the stage's mode as the caller asserted it: child, with
// the parent --parent-base-json names, or root when the flag is left out. An
// explicitly empty value is refused, so an empty variable cannot quietly turn
// a child stage into a root.
func baseStageParent(cmd *cli.Command) (appbaseimages.BaseImageParent, bool, error) {
	if !cmd.IsSet(flagParentBaseJSON) {
		return appbaseimages.BaseImageParent{}, false, nil
	}

	if cmd.String(flagParentBaseJSON) == "" {
		return appbaseimages.BaseImageParent{}, true, fmt.Errorf("--%s is empty: name the verified parent of a child stage, or leave the flag out for a root stage: %w", flagParentBaseJSON, errs.ErrUsage)
	}

	parent, err := childBaseParent(cmd)

	return parent, true, err
}

func childBaseParent(cmd *cli.Command) (appbaseimages.BaseImageParent, error) {
	var parent appbaseimages.BaseImageParent

	decoder := json.NewDecoder(strings.NewReader(cmd.String(flagParentBaseJSON)))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&parent); err != nil {
		return parent, fmt.Errorf("invalid explicit parent projection: %w: %w", err, errs.ErrInvalidConfig)
	}

	if err := decoder.Decode(new(any)); err != io.EOF {
		return parent, fmt.Errorf("explicit parent projection must contain one object: %w", errs.ErrInvalidConfig)
	}

	return parent, nil
}

// readBaseStagePlanFile reads the plan file and admits it as a root stage or
// as a child stage of the caller's parent, whichever the caller asserted.
func readBaseStagePlanFile(cmd *cli.Command) (pipeline.ReleaseImagesPlan, error) {
	plan, _, _, err := readBaseStage(cmd)

	return plan, err
}

// readBaseStage admits the stage plan against the caller's parent assertion
// and returns both, so a verb that also acts on the parent parses it once.
func readBaseStage(cmd *cli.Command) (pipeline.ReleaseImagesPlan, appbaseimages.BaseImageParent, bool, error) {
	parent, child, err := baseStageParent(cmd)
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, appbaseimages.BaseImageParent{}, false, err
	}

	body, err := cliio.ReadRegularFile(cmd.String(flagPlan))
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, appbaseimages.BaseImageParent{}, false, err
	}

	// A base stage has no release: its tags are content-addressed, as
	// admitBaseStagePublication reads them too. An image of another kind is
	// refused first, as no base, rather than as one without a release tag.
	var kinds pipeline.ReleaseImagesPlan
	if json.Unmarshal(body, &kinds) == nil {
		for _, image := range kinds.Images {
			if image.ImageKind != string(imageledger.ImageKindBase) {
				return pipeline.ReleaseImagesPlan{}, appbaseimages.BaseImageParent{}, false, fmt.Errorf("a base stage plan holds base images only, not %q: %w", image.Name, errs.ErrInvalidConfig)
			}
		}
	}

	plan, err := pipeline.ReadImageBuildPlan(string(body), cmd.String(flagImageRepository), "")
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, appbaseimages.BaseImageParent{}, false, err
	}

	if child {
		err = appbaseimages.ValidateChildBasePlan(plan, cmd.String(flagImageRepository), parent)
	} else {
		err = appbaseimages.ValidateRootBasePlan(plan, cmd.String(flagImageRepository))
	}

	if err == nil {
		err = requireStageFlavors(plan, cmd.String(flagStageFlavors))
	}

	if err != nil {
		return pipeline.ReleaseImagesPlan{}, appbaseimages.BaseImageParent{}, false, err
	}

	return plan, parent, child, nil
}

func baseStagePlanCmd() *cli.Command {
	runnerInput := commonflags.RunnerInput()
	runnerInput.Usage = "runner input of the calling layer as it passed it, name=value, such as build-runs-on-linux-arm64=[\"arm64\"] (repeatable, at least one); " +
		"a planned build whose image build runner input has no value is refused"

	return &cli.Command{
		Name:  subCmdPlan,
		Usage: "admit a resolved consumer base stage plan, freeze it for native jobs and emit its builds, build-matrix, builds-by-name and layouts outputs",
		Description: `Admits a root stage, one image built from no parent, or with
--parent-base-json a child stage: one image, or siblings, on that one parent.
The protected caller must independently verify the parent with Cosign, its
trust key, source/workflow and input ID before it supplies --parent-base-json;
the verbs only bind that assertion to the plan's registry input and unsigned
lineage, never authenticate the parent or traverse a graph.

The layer passes its runner inputs with --runner-input, as release-images
plan takes them; a build of a platform whose image build runner input has no
value is refused here, before the plan is written. A base stage is never
planned unchecked: without any --runner-input the plan is refused.`,
		// A --runner-input value is a JSON array, whose commas separate nothing.
		DisableSliceFlagSeparator: true,
		Flags: append(imageJobFlags("base-images"),
			&cli.StringFlag{Name: flagOutput, Required: true, Usage: "admitted plan output file"},
			runnerInput,
		),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			plan, err := readBaseStagePlanFile(cmd)
			if err != nil {
				return err
			}

			outputs, err := baseStagePlanOutputs(plan)
			if err != nil {
				return err
			}

			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				runnerInputs, err := commonflags.RunnerInputs(cmd, dep.Platform)
				if err != nil {
					return err
				}

				if runnerInputs == nil {
					return fmt.Errorf("a base stage plan needs the layer's runner inputs: pass --%s for each: %w", commonflags.FlagRunnerInput, errs.ErrUsage)
				}

				if err := runnerInputs.Admit(plan.RunnerNeeds()); err != nil {
					return err
				}

				if err := appsnapshot.WriteJSON(cmd.String(flagOutput), plan); err != nil {
					return err
				}

				for _, output := range outputs {
					if err := dep.OutputSink.Set(ctx, output.key, output.value); err != nil {
						return err
					}
				}

				return nil
			})
		},
	}
}

type planOutput struct{ key, value string }

// baseStagePlanOutputs is what a base stage plan emits. The builds output is
// the matrix a layer schedules its native build jobs from, as release-images
// plan emits it; build-matrix and builds-by-name are the same builds as
// matrix rows, whose values Forgejo shows in the job names, and by those
// values (see pipeline.Matrix); layouts is pipeline's Layouts. A name is held
// to the flavor rule and has no space.
func baseStagePlanOutputs(plan pipeline.ReleaseImagesPlan) ([]planOutput, error) {
	byName, err := plan.BuildsByName()
	if err != nil {
		return nil, err
	}

	outputs := make([]planOutput, 0, 4)

	for _, output := range []struct {
		key   string
		value any
	}{{"builds", plan.Builds}, {"build-matrix", plan.BuildMatrix()}, {"builds-by-name", byName}} {
		body, err := json.Marshal(output.value)
		if err != nil {
			return nil, err
		}

		outputs = append(outputs, planOutput{output.key, string(body)})
	}

	return append(outputs, planOutput{"layouts", plan.Layouts()}), nil
}

// baseStageFetchCmd fetches the parent of every build of a child stage in one
// call, for layers that schedule a stage instead of one job per build.
func baseStageFetchCmd() *cli.Command {
	return &cli.Command{
		Name:  "fetch-inputs",
		Usage: "fetch the pinned parent of every build of a child stage on one architecture, without running consumer code",
		Description: `Admits the plan as a child stage of --parent-base-json, then fetches the
registry inputs of each build of --arch into <inputs-dir>/<name>-arch-<arch>,
the directory base-images build --inputs-dir reads. --inputs-dir must not hold
a build's directory yet. A stage with no build of --arch fetches nothing. A
root stage has no parent to fetch.`,
		Flags: append(append(imageJobFlags("base-images"), registryPullFlags()...), parentBaseStageFlag(true),
			&cli.StringFlag{Name: flagArch, Required: true, Usage: "architecture whose builds are fetched, the native build job's own: amd64 or arm64"},
			&cli.StringFlag{Name: flagInputsDir, Required: true, Usage: "relative run-scoped directory the builds' inputs are fetched under"}),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if !filepath.IsLocal(cmd.String(flagInputsDir)) {
				return fmt.Errorf("the parent fetch requires a safe relative --inputs-dir: %w", errs.ErrUsage)
			}

			plan, err := readBaseStagePlanFile(cmd)
			if err != nil {
				return err
			}

			builds := releaseImageBuildsOf(plan, cmd.String(flagArch))
			if len(builds) == 0 {
				return nil
			}

			registry, err := registryForInputPull(cmd, builds)
			if err != nil {
				return err
			}

			for _, build := range builds {
				input := releaseImageBuildInput(cmd, build)
				input.AuthFile = cmd.String(flagAuthFile)

				directory := filepath.Join(cmd.String(flagInputsDir), build.Name+"-arch-"+build.Arch)
				if err := appcontainer.FetchReleaseBuildInputs(ctx, registry, input, build.RegistryInputs, directory); err != nil {
					return err
				}
			}

			return nil
		},
	}
}

func baseStagePublishCmd() *cli.Command {
	return &cli.Command{
		Name:  subCmdPublish,
		Usage: "scan/gate every layout of the stage, publish unsigned candidates and write a canonical payload; a child keeps its parent lineage",
		Description: `Output is a new workspace containing dist/base-images.json and premade-sboms/.
Transport and verify the entire workspace with release dist-digest and
validate dist --canonical-payload before trusted base-images sign/promote. No
final tags or signatures are produced here.`,
		// --layout-source takes arch=PATH, and a path may hold a comma.
		DisableSliceFlagSeparator: true,
		Flags:                     baseStagePublishFlags(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			plan, parent, child, err := readBaseStage(cmd)
			if err != nil {
				return err
			}

			input, err := baseStagePublicationInput(cmd, plan)
			if err != nil {
				return err
			}

			registry := ociregistry.WithAuthFile(cmd.String(flagAuthFile))
			if child {
				return appbaseimages.PublishChildBase(ctx, registry, os.Stderr, appbaseimages.PublishChildBaseInput{PublishRootBaseInput: input, ParentBase: parent})
			}

			return appbaseimages.PublishRootBase(ctx, registry, os.Stderr, input)
		},
	}
}

func baseStagePublishFlags() []cli.Flag {
	return append(append(imageJobFlags("base-images"), commonflags.TrivyDBFlags()...), registryRetryAttemptsFlag(),
		ledgerAuthFileFlag("staging registry auth file; never signing/publication credentials"),
		&cli.StringSliceFlag{Name: flagLayoutSource, Usage: "native job artifact root as amd64=PATH or arm64=PATH, one per built architecture (repeatable), as release-images publish takes them; admitted and read without copying"},
		&cli.StringFlag{Name: flagOutputDir, Required: true, Usage: "new canonical payload directory with an existing parent"},
	)
}

func baseStagePublicationInput(cmd *cli.Command, plan pipeline.ReleaseImagesPlan) (appbaseimages.PublishRootBaseInput, error) {
	if cmd.String(flagAuthFile) == "" {
		return appbaseimages.PublishRootBaseInput{}, fmt.Errorf("base stage publication requires --auth-file: %w", errs.ErrUsage)
	}

	sources, err := appcontainer.ParseReleaseImageLayoutSources(cmd.StringSlice(flagLayoutSource))
	if err != nil {
		return appbaseimages.PublishRootBaseInput{}, err
	}

	if len(sources) == 0 {
		return appbaseimages.PublishRootBaseInput{}, fmt.Errorf("base stage publication takes a --%s for each built architecture: %w", flagLayoutSource, errs.ErrUsage)
	}

	scanner, err := imageScanner(cmd)
	if err != nil {
		return appbaseimages.PublishRootBaseInput{}, err
	}

	return appbaseimages.PublishRootBaseInput{
		Plan: plan, ExpectedRepository: cmd.String(flagImageRepository),
		LayoutSources: sources, OutputDir: cmd.String(flagOutputDir), AuthFile: cmd.String(flagAuthFile),
		SourceSHA: cmd.String(flagReleaseSHA), ServerURL: cienv.ServerURLOf(cmd), Repository: cienv.RepositoryOf(cmd),
		RetryAttempts: cmd.Int(commonflags.FlagRetryAttempts), Trivy: scanner, Syft: syft.New(), Gate: thresholdGate(scanner, deps.Annotator(cmd)),
	}, nil
}
