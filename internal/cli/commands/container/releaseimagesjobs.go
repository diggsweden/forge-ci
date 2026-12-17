// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/kaniko"
	"github.com/diggsweden/forge-ci/internal/adapters/ociregistry"
	"github.com/diggsweden/forge-ci/internal/adapters/syft"
	"github.com/diggsweden/forge-ci/internal/adapters/trivy"
	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/cli/deps"
	"github.com/diggsweden/forge-ci/internal/cli/dryrun"
	"github.com/diggsweden/forge-ci/internal/cli/regflags"
	"github.com/diggsweden/forge-ci/internal/cliio"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// The release-images job verbs every forge runs, from the plan file
// `release-images plan --output` wrote: a build job per architecture (GitLab)
// or per image and architecture (Forgejo, with --image) stages layouts, and
// one job publishes them all.
const (
	flagReleaseSHA   = "release-sha"
	flagLayoutSource = "layout-source"
	flagSourceDir    = "source-dir"
	flagCreated      = "created"
	// flagBuildSecretsFile names the JSON envelope of the opt-in build
	// secrets, {"NAME":"value"}: a file, or "-" for stdin.
	flagBuildSecretsFile = "build-secrets-file"
)

func releaseImagesBuildCmd() *cli.Command {
	return nativeImagesBuildCmd(readReleaseImagesPlanFile, releaseImagesJobFlags())
}

// Both native boundaries share build execution, but retain distinct admission
// and the job flags it reads.
func nativeImagesBuildCmd(readPlan func(*cli.Command) (pipeline.ReleaseImagesPlan, error), jobFlags []cli.Flag) *cli.Command {
	return &cli.Command{
		Name:  subCmdBuild,
		Usage: "build every planned release image of one architecture to staged layouts, with no registry write",
		Description: `Reads the plan file release-images plan --output wrote and builds each
build of --arch on this native runner with the selected image builder into
<metadata-dir>/<name>-arch-<arch>.
Nothing is pushed: release-images publish uploads the layouts once every
architecture is built. The images carry the source, revision, title and
version labels, the url, documentation, ref.name (the final tag) and created
labels, then the labels the plan declares. An architecture the plan does not
build is no error: the job has nothing to do.

Declared extract.binary.paths are copied from the complete retained runtime
layout before parent-layer omission, without another build. --binaries-dir
(default binaries) receives <basename>-linux-<arch> executable regular files.
Keep that root separate from --metadata-dir and upload and sign assets separately.

A build whose plan names build-secrets reads their values from the
--build-secrets-file envelope, {"NAME":"value"}, and gets each as a buildah
secret mount, id=<lowercased name>, for its RUN steps alone: never a build
argument, a label or a file of the layout, and removed after the build. The
consumer's build code can read them. On a GitHub or Forgejo runner each
declared value is masked in the log first. kaniko is refused for a job that
holds build secrets.

EXAMPLE:
   forge-ci container release-images build --image-plan plan.json --arch amd64 --image-repository registry.example.com/group/app --tag v1.2.3 --release-sha "$(git rev-parse HEAD)" --created 2026-01-02T03:04:05Z --source-dir consumer --metadata-dir staged`,
		Flags: append(append(jobFlags,
			&cli.StringFlag{Name: flagCacheRepo, Usage: "optional anonymous-readable registry layer cache; access is checked before build, private caches require separate materialization; never exports cache layers"},
			&cli.BoolFlag{Name: "cache-from-published", Usage: "best-effort read-only layer cache from each image's own published repository when --cache-repo is empty and the repository is anonymously readable; never exports cache layers"},
			&cli.StringFlag{Name: flagArch, Required: true, Usage: "architecture to build, the host's own: amd64 or arm64"},
			&cli.StringFlag{Name: flagSourceDir, Value: ".", Usage: "release checkout the plan's Containerfile and context paths are relative to"},
			&cli.StringFlag{Name: flagCreated, Required: true, Usage: "RFC3339 creation time for the image label and backend timestamp policy"},
			&cli.StringFlag{Name: flagMetadataDir, Required: true, Usage: "directory the staged <name>-arch-<arch> layouts are written under, relative to and inside the working directory; keep it outside the build context by running from above the checkout with --source-dir"},
			&cli.StringFlag{Name: "binaries-dir", Value: "binaries", Usage: "release asset root for declared binary paths; must not overlap metadata-dir"},
			&cli.StringFlag{Name: flagInputsDir, Usage: "secret-free prepared inputs root, with a <name>-arch-<arch> fetch-inputs directory for every build with registry inputs; the others build unprepared"},
			&cli.StringFlag{Name: flagImage, Usage: "build only this planned image of --arch, for a job per image; an image the plan does not build on --arch is refused"},
			&cli.StringFlag{Name: flagBuildSecretsFile, Usage: "file holding the build-secrets envelope, a JSON object {\"NAME\":\"value\"} with every name the plan's builds declare (\"-\" reads stdin); the values never reach argv, a log or the layout"},
		), imageBuilderFlags()...),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runNativeImagesBuild(ctx, cmd, readPlan)
		},
	}
}

type nativeBuildOptions struct {
	Arch               string
	Tag                string
	ReleaseSHA         string
	Created            string
	SourceDir          string
	MetadataDir        string
	BinariesDir        string
	CacheRepo          string
	CacheFromPublished bool
	InputsDir          string
	Image              string
	BuildSecretsFile   string
	RetryAttempts      int
}

func nativeBuildOptionsFromCmd(cmd *cli.Command) nativeBuildOptions {
	return nativeBuildOptions{
		Arch:               cmd.String(flagArch),
		Tag:                cmd.String(flagTag),
		ReleaseSHA:         cmd.String(flagReleaseSHA),
		Created:            cmd.String(flagCreated),
		SourceDir:          cmd.String(flagSourceDir),
		MetadataDir:        cmd.String(flagMetadataDir),
		BinariesDir:        cmd.String("binaries-dir"),
		CacheRepo:          cmd.String(flagCacheRepo),
		CacheFromPublished: cmd.Bool("cache-from-published"),
		InputsDir:          cmd.String(flagInputsDir),
		Image:              cmd.String(flagImage),
		BuildSecretsFile:   cmd.String(flagBuildSecretsFile),
		RetryAttempts:      cmd.Int(commonflags.FlagRetryAttempts),
	}
}

func runNativeImagesBuild(ctx context.Context, cmd *cli.Command, readPlan func(*cli.Command) (pipeline.ReleaseImagesPlan, error)) error {
	plan, err := readPlan(cmd)
	if err != nil {
		return err
	}

	return executeNativeImagesBuild(ctx, cmd, plan, nativeBuildOptionsFromCmd(cmd))
}

func executeNativeImagesBuild(ctx context.Context, cmd *cli.Command, plan pipeline.ReleaseImagesPlan, opt nativeBuildOptions) error {
	builder, err := imageBuilderFromCmd(cmd)
	if err != nil {
		return err
	}

	builds, err := selectNativeImageBuilds(opt, plan)
	if err != nil {
		return err
	}

	envelope, err := regflags.FileOrEnv(opt.BuildSecretsFile)
	if err != nil {
		return fmt.Errorf("read --%s: %w", flagBuildSecretsFile, err)
	}

	if err := admitReleaseImageBuilds(cmd, opt, builder, builds, envelope); err != nil {
		return err
	}

	if len(builds) > 0 {
		if err := appcontainer.AdmitBuildCacheRepository(ctx, ociregistry.NewAnonymous(), opt.CacheRepo); err != nil {
			return err
		}
	}

	for _, build := range builds {
		cacheRepo := resolveNativeBuildCacheRepo(ctx, opt.CacheRepo, opt.CacheFromPublished, build.ImageRepository)
		if err := stageReleaseImageBuildWithOpts(ctx, cmd, opt, builder, build, releaseImageBaseRef(plan, build.Name), cacheRepo, envelope); err != nil {
			return fmt.Errorf("release image %s (%s): %w", build.Name, build.Arch, err)
		}
	}

	_, _ = fmt.Fprintf(os.Stderr, "release images: %d %s layout(s) staged\n", len(builds), opt.Arch)

	return nil
}

func selectNativeImageBuilds(opt nativeBuildOptions, plan pipeline.ReleaseImagesPlan) ([]pipeline.ReleaseImageBuild, error) {
	if opt.CacheRepo != "" && !domaincontainer.ValidRepositoryName(opt.CacheRepo) {
		return nil, fmt.Errorf("cache-repo must be an explicit registry repository: %w", errs.ErrUsage)
	}

	builds := releaseImageBuildsOf(plan, opt.Arch)

	if opt.Image != "" {
		builds = slices.DeleteFunc(builds, func(build pipeline.ReleaseImageBuild) bool { return build.Name != opt.Image })
		if len(builds) == 0 {
			return nil, fmt.Errorf("the plan builds no image %q on %s: %w", opt.Image, opt.Arch, errs.ErrUsage)
		}
	}

	if opt.InputsDir != "" && !filepath.IsLocal(opt.InputsDir) {
		return nil, fmt.Errorf("inputs-dir must be a safe relative directory: %w", errs.ErrUsage)
	}

	return builds, nil
}

func resolveNativeBuildCacheRepo(ctx context.Context, explicitCache string, cacheFromPublished bool, imageRepo string) string {
	if explicitCache != "" || !cacheFromPublished {
		return explicitCache
	}

	if appcontainer.AdmitBuildCacheRepository(ctx, ociregistry.NewAnonymous(), imageRepo) == nil {
		return imageRepo
	}

	return ""
}

// releaseImageBaseRef is the digest-pinned base the plan names for image
// name, or empty.
func releaseImageBaseRef(plan pipeline.ReleaseImagesPlan, name string) string {
	for _, image := range plan.Images {
		if image.Name == name {
			return image.BaseRef
		}
	}

	return ""
}

// admitReleaseImageBuilds checks the whole native share before the first
// build, then masks the declared secret values on a runner that reads masks.
func admitReleaseImageBuilds(cmd *cli.Command, opt nativeBuildOptions, builder imageBuilder, builds []pipeline.ReleaseImageBuild, envelope string) error {
	if err := admitBuildSecretsJob(builder, builds, envelope); err != nil {
		return err
	}

	for _, build := range builds {
		if len(build.BinaryPaths) > 0 {
			if err := appcontainer.AdmitBinaryOutputRoots(opt.MetadataDir, opt.BinariesDir); err != nil {
				return err
			}
		}

		if err := validateReleaseImageBuilder(builder, build, opt.InputsDir != ""); err != nil {
			return err
		}

		if err := checkReleaseImageSecrets(build, envelope); err != nil {
			return err
		}
	}

	if !runcontext.GitHubActionsCompatible(os.Getenv) {
		return nil
	}

	return appcontainer.MaskBuildSecrets(cmp.Or[io.Writer](cmd.Root().Writer, os.Stdout), declaredBuildSecrets(builds), envelope)
}

// admitBuildSecretsJob refuses kaniko for a job that holds build secrets at
// all, also for its builds that declare none: kaniko runs every RUN step in
// the job's own filesystem, where the secrets of the job are.
func admitBuildSecretsJob(builder imageBuilder, builds []pipeline.ReleaseImageBuild, envelope string) error {
	if _, isKaniko := builder.(*kaniko.Adapter); !isKaniko {
		return nil
	}

	if envelope != "" || len(declaredBuildSecrets(builds)) > 0 {
		return fmt.Errorf("the job holds build secrets: %w", kaniko.ErrSecrets)
	}

	return nil
}

// declaredBuildSecrets is every secret name the builds declare, once each.
func declaredBuildSecrets(builds []pipeline.ReleaseImageBuild) []string {
	var names []string

	for _, build := range builds {
		for _, name := range build.BuildSecrets {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}

	return names
}

// checkReleaseImageSecrets refuses, before any build, a build whose declared
// secrets the envelope does not hold.
func checkReleaseImageSecrets(build pipeline.ReleaseImageBuild, envelope string) error {
	if len(build.BuildSecrets) == 0 {
		return nil
	}

	if envelope == "" {
		return fmt.Errorf("release image %s declares build-secrets %v: pass their envelope with --%s: %w", build.Name, build.BuildSecrets, flagBuildSecretsFile, errs.ErrMissingInput)
	}

	if err := appcontainer.CheckBuildSecrets(build.BuildSecrets, envelope); err != nil {
		return fmt.Errorf("release image %s: %w", build.Name, err)
	}

	return nil
}

// stageReleaseImageBuild stages one planned build, from its prepared inputs
// when it has registry inputs, with its declared secrets mounted for the
// build alone, in a private directory outside the context and the layout that
// is removed when the build ends. A build that pulls its base, baseRef,
// itself, without a credential, leaves the base's layers out of its layout:
// publish fetches them. A fetched parent's build keeps them, as publish holds
// no credential for it.
func stageReleaseImageBuild(ctx context.Context, cmd *cli.Command, builder imageBuilder, build pipeline.ReleaseImageBuild, baseRef, cacheRepo, envelope string) error {
	return stageReleaseImageBuildWithOpts(ctx, cmd, nativeBuildOptionsFromCmd(cmd), builder, build, baseRef, cacheRepo, envelope)
}

func stageReleaseImageBuildWithOpts(ctx context.Context, cmd *cli.Command, opt nativeBuildOptions, builder imageBuilder, build pipeline.ReleaseImageBuild, baseRef, cacheRepo, envelope string) error {
	root, err := cienv.TempRoot("")
	if err != nil {
		return err
	}

	mounts, removeSecrets, err := appcontainer.MountBuildSecrets(root, build.BuildSecrets, envelope)
	if err != nil {
		return err
	}
	defer removeSecrets()

	input := releaseImageBuildInputWithOpts(cmd, opt, build)
	input.CacheRepo = cacheRepo
	input.Secrets = mounts

	if opt.InputsDir != "" && len(build.RegistryInputs) > 0 {
		return stagePreparedReleaseImageBuild(ctx, builder, build, input, filepath.Join(opt.InputsDir, build.Name+"-arch-"+build.Arch))
	}

	input.BaseRef, input.Base = baseRef, ociregistry.NewAnonymous()

	_, err = appcontainer.StageSignerImageArch(ctx, signerImageTool{builder}, ociregistry.NewAnonymous(), os.Stderr, input)

	return err
}

// releaseImageBuildsOf is the planned builds of arch, in plan order: the work
// of that architecture's build job, none when the plan builds no image of it.
func releaseImageBuildsOf(plan pipeline.ReleaseImagesPlan, arch string) []pipeline.ReleaseImageBuild {
	var builds []pipeline.ReleaseImageBuild

	for _, build := range plan.Builds {
		if build.Arch == arch {
			builds = append(builds, build)
		}
	}

	return builds
}

// releaseImageBuildInput binds one planned native build to its source.
func releaseImageBuildInput(cmd *cli.Command, build pipeline.ReleaseImageBuild) appcontainer.SignerImageBuildArchInput {
	return releaseImageBuildInputWithOpts(cmd, nativeBuildOptionsFromCmd(cmd), build)
}

func releaseImageBuildInputWithOpts(cmd *cli.Command, opt nativeBuildOptions, build pipeline.ReleaseImageBuild) appcontainer.SignerImageBuildArchInput {
	source := opt.SourceDir
	sourceURL := strings.TrimRight(cienv.ServerURLOf(cmd), "/") + "/" + cienv.RepositoryOf(cmd)

	// A base has no release: its tag is content-addressed, so it is built
	// with no version label.
	var version []string
	if opt.Tag != "" {
		version = []string{"org.opencontainers.image.version=" + opt.Tag}
	}

	labels := slices.Concat(version, []string{
		"org.opencontainers.image.url=" + sourceURL,
		"org.opencontainers.image.documentation=" + sourceURL + "#readme",
		"org.opencontainers.image.ref.name=" + build.FinalTagName,
		"org.opencontainers.image.created=" + opt.Created,
	}, splitSignerLines(build.Labels))

	return appcontainer.SignerImageBuildArchInput{
		Arch:              build.Arch,
		HostArch:          runtime.GOARCH,
		SourceSHA:         cmp.Or(build.Revision, opt.ReleaseSHA),
		Created:           opt.Created,
		ServerURL:         cienv.ServerURLOf(cmd),
		Repository:        cienv.RepositoryOf(cmd),
		ImageRepository:   build.ImageRepository,
		TagName:           build.CandidateTag,
		Name:              build.Name,
		Title:             build.Name,
		Containerfile:     filepath.Join(source, build.ContainerFile),
		Context:           filepath.Join(source, build.Context),
		Target:            build.Target,
		BuildArgs:         splitSignerLines(build.BuildArgs),
		Labels:            labels,
		MetadataDir:       filepath.Join(opt.MetadataDir, build.Name+"-arch-"+build.Arch),
		CacheRepo:         opt.CacheRepo,
		BinaryPaths:       slices.Clone(build.BinaryPaths),
		BinariesDir:       opt.BinariesDir,
		RetryAttempts:     opt.RetryAttempts,
		BuilderMaterialID: build.BuilderMaterialID,
	}
}

func validatePublishAuthFlags(cmd *cli.Command) error {
	if dryrun.Enabled(cmd) && (cmd.String(flagAuthFile) != "" || cmd.Bool("split-ledgers")) {
		return fmt.Errorf("dry-run forbids auth-file and split-ledgers: %w", errs.ErrUsage)
	}

	if !dryrun.Enabled(cmd) && cmd.String(flagAuthFile) == "" {
		return fmt.Errorf("release-images publish pushes images: pass --auth-file: %w", errs.ErrUsage)
	}

	return nil
}

func releaseImagesPublishCmd() *cli.Command {
	return &cli.Command{
		Name:  subCmdPublish,
		Usage: "scan, assemble and push every planned release image from its staged layouts, and write the release-images ledger",
		// --layout-source takes arch=PATH, and a path may hold a comma.
		DisableSliceFlagSeparator: true,
		Description: `Reads the plan file and admits one --layout-source arch=PATH per built
architecture, each native job's own root: it must hold exactly that
architecture's planned <name>-arch-<arch> layouts, with no other entry and no
link. Into a layout whose build left out its base's layers, it puts those
layers back, fetched from the planned base's repository and verified; it
writes nothing else there. Then it verifies and scans every staged architecture layout of
every image, and only when all of them pass pushes each index under its
staging candidate tag and records its exact served digest. The ledger
release-images.json, the Trivy results and the index manifests are written to
--output-dir, for the signer to import. Every image is scanned and gated at
the scan-severity threshold its plan records; the administrator policy
decides whether findings block.

--dry-run performs the same complete-set admission and scan gates without
publishing or writing a publication ledger. It uses anonymous reads only and
refuses auth-file and split-ledgers. Scan reports remain in output-dir.

--digest-only publishes one native architecture per image without tags, index
or ledger, retaining <name>-image.json records for unsigned development jobs.
It uses the same complete-set scan/admission barrier and digest readback.

EXAMPLE:
   forge-ci container release-images publish --image-plan plan.json --image-repository registry.example.com/group/app --tag v1.2.3 --release-sha "$(git rev-parse HEAD)" --layout-source amd64=layouts-amd64 --layout-source arm64=layouts-arm64 --output-dir images --auth-file auth.json`,
		Flags: append(append(releaseImagesJobFlags(), commonflags.TrivyDBFlags()...),
			ledgerAuthFileFlag("registry auth file that may push to --image-repository"),
			&cli.StringSliceFlag{Name: flagLayoutSource, Usage: "native job artifact root as amd64=PATH or arm64=PATH, one per built architecture (repeatable); admitted and read in place, not copied"},
			&cli.StringFlag{Name: flagOutputDir, Required: true, Usage: "directory for release-images.json and the scan evidence; must not exist yet"},
			&cli.BoolFlag{Name: "prepublication-sboms", Usage: "retain release-image platform inventories and pin signer-ready index SBOM bytes"},
			&cli.BoolFlag{Name: "split-ledgers", Usage: "after aggregate publication, bind all entries to the plan and write <name>-release-images.json per image for independent signing policies"},
			dryrun.Flag("registry writes and the publication ledger (admits and scans the build-only layouts with anonymous reads; refuses --auth-file and --split-ledgers)"),
			&cli.BoolFlag{Name: "digest-only", Usage: "publish one native architecture per image without tags/index/ledger; retain <name>-image.json records for unsigned development consumers"},
		),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := validateDigestOnlyFlags(cmd); err != nil {
				return err
			}

			plan, err := readReleaseImagesPlanFile(cmd)
			if err != nil {
				return err
			}

			if err := validatePublishAuthFlags(cmd); err != nil {
				return err
			}

			sources, err := appcontainer.ParseReleaseImageLayoutSources(cmd.StringSlice(flagLayoutSource))
			if err != nil {
				return err
			}

			scanner, err := imageScanner(cmd)
			if err != nil {
				return err
			}

			return deps.FromCmd(ctx, cmd, func(dep *deps.Deps) error {
				return executeReleaseImagesPublish(ctx, cmd, dep, plan, nativePublishOptions{
					LayoutSources:       sources,
					OutputDir:           cmd.String(flagOutputDir),
					ImageRepository:     cmd.String(flagImageRepository),
					AuthFile:            cmd.String(flagAuthFile),
					ReleaseTag:          cmd.String(flagTag),
					ReleaseSHA:          cmd.String(flagReleaseSHA),
					RetryAttempts:       cmd.Int(commonflags.FlagRetryAttempts),
					PrepublicationSBOMs: cmd.Bool("prepublication-sboms") || cmd.String(flagTarget) != "",
					SplitLedgers:        cmd.Bool("split-ledgers"),
					DigestOnly:          cmd.Bool("digest-only"),
					DryRun:              dryrun.Enabled(cmd),
				}, scanner)
			})
		},
	}
}

type nativePublishOptions struct {
	LayoutSources       map[string]string
	OutputDir           string
	ImageRepository     string
	AuthFile            string
	ReleaseTag          string
	ReleaseSHA          string
	RetryAttempts       int
	PrepublicationSBOMs bool
	SplitLedgers        bool
	DigestOnly          bool
	DryRun              bool
}

func executeReleaseImagesPublish(
	ctx context.Context,
	cmd *cli.Command,
	dep *deps.Deps,
	plan pipeline.ReleaseImagesPlan,
	opt nativePublishOptions,
	scanner *trivy.Adapter,
) error {
	cacheDir, err := os.MkdirTemp("", "forge-ci-base-blobs-*")
	if err != nil {
		return fmt.Errorf("create base-layer cache directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(cacheDir) }()

	registry := ociregistry.NewAnonymous()
	if !opt.DryRun {
		registry = ociregistry.WithAuthFile(opt.AuthFile)
	}

	registry = registry.WithBaseLayerCache(cacheDir)

	err = appcontainer.PublishReleaseImages(ctx, registry, dep.SummarySink, os.Stderr, appcontainer.PublishReleaseImagesInput{
		SourceDateEpoch:     cienv.SourceDateEpoch(),
		Plan:                plan,
		LayoutSources:       opt.LayoutSources,
		OutputDir:           opt.OutputDir,
		AuthFile:            opt.AuthFile,
		ReleaseTag:          opt.ReleaseTag,
		ReleaseSHA:          opt.ReleaseSHA,
		ServerURL:           cienv.ServerURLOf(cmd),
		Repository:          cienv.RepositoryOf(cmd),
		RetryAttempts:       opt.RetryAttempts,
		Trivy:               scanner,
		Syft:                syft.New(),
		PrepublicationSBOMs: opt.PrepublicationSBOMs,
		DigestOnly:          opt.DigestOnly,
		DryRun:              opt.DryRun,
		Gate:                thresholdGate(scanner, deps.Annotator(cmd)),
	})
	if err != nil {
		return err
	}

	if opt.DryRun || opt.DigestOnly {
		return nil
	}

	return emitPublishedImageDigests(ctx, dep, plan, opt)
}

func emitPublishedImageDigests(ctx context.Context, dep *deps.Deps, plan pipeline.ReleaseImagesPlan, opt nativePublishOptions) error {
	if opt.SplitLedgers {
		if err := appcontainer.WriteImagePolicyLedgers(plan, opt.OutputDir, opt.ImageRepository, opt.ReleaseTag); err != nil {
			return err
		}
	}

	entries, _, err := appcontainer.LoadReleaseImagesLedger(appcontainer.ReleaseImagesLedgerInput{
		DistDir: opt.OutputDir, Ledger: filepath.Join(opt.OutputDir, "release-images.json"),
		ExpectedImageRepository: opt.ImageRepository, ReleaseTag: opt.ReleaseTag, NonEmpty: true,
	})
	if err != nil {
		return err
	}

	digests := map[string]string{}

	for _, image := range plan.Images {
		for _, entry := range entries {
			if entry.FinalTag == image.ImageRepository+":"+image.FinalTagName {
				digests[image.Name] = entry.Digest
			}
		}
	}

	body, err := json.Marshal(digests)
	if err != nil {
		return err
	}

	return dep.OutputSink.Set(ctx, "image-digests", string(body))
}

func validateDigestOnlyFlags(cmd *cli.Command) error {
	if cmd.Bool("digest-only") && (dryrun.Enabled(cmd) || cmd.Bool("split-ledgers") || cmd.Bool("prepublication-sboms") || cmd.String(flagTarget) != "") {
		return fmt.Errorf("digest-only conflicts with dry-run or release ledger/evidence outputs: %w", errs.ErrUsage)
	}

	return nil
}

func releaseImagesJobFlags() []cli.Flag {
	// The release tag follows the plan and its repository, before the source.
	job := slices.Insert(imageJobFlags("release-images"), 2, cli.Flag(&cli.StringFlag{Name: flagTag, Required: true, Usage: "release tag the plan was made for, e.g. v1.2.3"}))

	return slices.Concat([]cli.Flag{
		&cli.StringFlag{Name: "recipe-sha", Usage: "independent workflow recipe commit expectation for an explicit custom-policy plan"},
		&cli.StringFlag{Name: flagTarget, Usage: "target in an explicit runtime-policy plan; still requires independent image-repository, tag (run tag) and release-sha expectations"},
	}, job, []cli.Flag{registryRetryAttemptsFlag()})
}

// imageJobFlags are what every native image job verb takes: the plan file,
// the repository it publishes to and the source the images are built from.
// A base stage takes no more: its tags are content-addressed, so no release
// tag names them. group is the command group whose plan verb wrote the plan.
func imageJobFlags(group string) []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: flagPlan, Required: true, Usage: "plan file " + group + " plan --output wrote"},
		&cli.StringFlag{Name: flagImageRepository, Required: true, Usage: "the one repository the plan publishes to; the plan is checked against it"},
		&cli.StringFlag{Name: flagReleaseSHA, Required: true, Usage: "release commit the images are built from and labelled with, unless the plan names a revision"},
	}
}

func registryRetryAttemptsFlag() cli.Flag {
	return commonflags.RetryAttempts(appcontainer.DefaultSignerImageAttempts, "registry attempts", cli.ValueSourceChain{})
}

// readReleaseImagesPlanFile reads the plan file and admits it again, against
// the destination and release tag this job was given, before any build.
func readReleaseImagesPlanFile(cmd *cli.Command) (pipeline.ReleaseImagesPlan, error) {
	body, err := cliio.ReadRegularFile(cmd.String(flagPlan))
	if err != nil {
		return pipeline.ReleaseImagesPlan{}, err
	}

	plan, err := pipeline.ReadImageBuildPlan(string(body), cmd.String(flagImageRepository), cmd.String(flagTag))
	if recipe := cmd.String("recipe-sha"); recipe != "" {
		if cmd.String(flagTarget) != "" {
			return pipeline.ReleaseImagesPlan{}, fmt.Errorf("recipe-sha and target are exclusive: %w", errs.ErrUsage)
		}

		plan, err = pipeline.ReadCustomImagesPlan(body, cmd.String(flagImageRepository), cmd.String(flagTag), cmd.String(flagReleaseSHA), recipe)
	}

	if target := cmd.String(flagTarget); target != "" {
		plan, err = pipeline.ReadRuntimeImagesPlan(body, target, cmd.String(flagImageRepository), cmd.String(flagTag), cmd.String(flagReleaseSHA))
	}

	if err != nil {
		return pipeline.ReleaseImagesPlan{}, err
	}

	return plan, appcontainer.ValidateNativeReleaseImagesPlan(plan)
}
