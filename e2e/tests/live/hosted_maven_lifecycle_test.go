// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
)

func TestGitHub_MavenLifecycle(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		for _, mode := range []string{"public", "private", "scans"} {
			t.Run(liveCase(t, mode), func(t *testing.T) {
				if os.Getenv("FORGE_CI_E2E_GHCR_SCRATCH") != "1" || mode == "scans" && os.Getenv("FORGE_CI_E2E_GITHUB_SCANS") != "1" {
					t.Skip("requires disposable GHCR publication and selected scan admission")
				}
				hostedLifecycle(t, openGitHubDriver(t), hostedConsumer{private: mode == "private", maven: true, scans: mode == "scans"})
			})
		}
	})
}

const hostedMavenDeclaration = `sign:
  method: sigstore
artifacts:
  - name: service
    project-type: maven
    working-directory: .
    build-type: application
    config: {java-version: 25}
    sboms: all
containers:
  - name: service
    from: [service]
    container-file: Containerfile
    context: .
    platforms: linux/amd64
    enable-slsa: true
`

func mavenConsumerSources(t *testing.T, files, change map[string]string) {
	t.Helper()
	const java = "src/main/java/se/digg/e2e/Greeting.java"
	for _, path := range []string{"pom.xml", java} {
		files[path] = string(readFixtureBytes(t, filepath.Join(fixturePath(t, "maven-lib"), path)))
	}
	change[java] = strings.Replace(files[java], "hello from forge-ci-e2e maven", reviewedGreeting, 1)
	if change[java] == files[java] {
		t.Fatal("missing Maven review marker")
	}
	files["Containerfile"] = "FROM scratch\nCOPY target/e2e-maven-lib-*.jar /service.jar\n"
}

func (consumer hostedConsumer) archive(t *testing.T, d *live.GitHubDriver, run live.RunResult, artifact string) *zip.Reader {
	t.Helper()
	raw, err := d.GitHubRunArchive(workContext(t), run, artifact, consumer.private)
	if err != nil {
		t.Fatalf("download %s: %v", artifact, err)
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}

	return archive
}

func (consumer hostedConsumer) checkMavenSnapshot(t *testing.T, d *live.GitHubDriver, pkg *live.ScratchPackage, run live.RunResult, head string, epoch int64) {
	t.Helper()
	raw := runtimeMember(t, consumer.archive(t, d, run, "snapshot-images-inputs"), "snapshot-plan.json")
	var plan struct {
		Version int    `json:"version"`
		Enabled bool   `json:"enabled"`
		Head    string `json:"source_sha"`
		Branch  string `json:"source_branch"`
		Epoch   string `json:"source_date_epoch"`
		Tag     string `json:"tag"`
		Builds  []struct {
			Name         string `json:"name"`
			Arch         string `json:"arch"`
			Tag          string `json:"tag"`
			Repository   string `json:"image_repository"`
			Dependencies []struct {
				Name        string `json:"name"`
				Destination string `json:"destination"`
				Type        string `json:"project_type"`
			} `json:"required_artifacts"`
		} `json:"builds"`
	}
	tag := branchSnapshotTag(hostedDevelopment, head)
	image := "ghcr.io/" + run.Repo.Owner + "/" + run.Repo.Name
	if json.Unmarshal(raw, &plan) != nil || plan.Version != 1 || !plan.Enabled || plan.Head != head || plan.Branch != hostedDevelopment ||
		plan.Epoch != strconv.FormatInt(epoch, 10) || plan.Tag != tag || len(plan.Builds) != 1 {
		t.Fatal("snapshot plan changed the reviewed source or platform count")
	}
	b := plan.Builds[0]
	if b.Name != "service" || b.Arch != "amd64" || b.Tag != tag || b.Repository != image || len(b.Dependencies) != 1 ||
		b.Dependencies[0].Name != "service" || b.Dependencies[0].Type != "maven" || b.Dependencies[0].Destination != "target" {
		t.Fatal("unexpected Maven handoff")
	}
	ref, _ := checkMavenImage(t, pkg, image, tag, head, hostedDevelopment)
	receipt := runtimeMember(t, consumer.archive(t, d, run, "snapshot-images"), "container-images.json")
	want := fmt.Sprintf(`[{"version":1,"source_sha":%q,"source_branch":"development","name":"service","image_repository":%q,"tag":%q,"digest":%q,"ref":%q,"platforms":["linux/amd64"]}]`, head, image, tag, ref.DigestStr(), ref.Name())
	if !sameSnapshotJSON(receipt, want) {
		t.Fatal("snapshot receipt differs from the private registry")
	}
}

func (consumer hostedConsumer) checkMavenDelivery(t *testing.T, d *live.GitHubDriver, pkg *live.ScratchPackage, run live.RunResult, final, key, assets string) {
	t.Helper()
	repository := run.Repo.Owner + "/" + run.Repo.Name
	archive := consumer.archive(t, d, run, "release-image-checkpoint")
	want, index, _ := serviceLedger(t, archive, repository, final, "service", releaseTag)
	ref, raw := checkMavenImage(t, pkg, "ghcr.io/"+repository, releaseTag, final, releaseTag)
	if ref.Name() != want.Name() || !bytes.Equal(raw, index) {
		t.Fatal("published service differs from signed checkpoint")
	}
	for _, tag := range []string{"v0.1", "v0"} {
		if recoveryTag(t, pkg, tag) != ref.DigestStr() {
			t.Fatalf("wrong release alias %s", tag)
		}
	}
	statement := readFixtureBytes(t, filepath.Join(assets, "image-provenance.intoto.json"))
	if !bytes.Equal(statement, runtimeMember(t, archive, "dist/slsa-provenance.intoto.json")) {
		t.Fatal("signed download differs from image checkpoint")
	}
	verified := verifyImageEvidence(workContext(t), t, ref.Name(), key)
	checkSource(t, verified, "https://github.com/"+repository, releaseTag, final)
}

// Bind GHCR metadata, the independently read index and the reviewed class.
func checkMavenImage(t *testing.T, pkg *live.ScratchPackage, image, tag, head, revision string) (name.Digest, []byte) {
	t.Helper()
	ctx := workContext(t)
	id, err := pkg.Confirm(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pkg.Manifest(ctx, tag)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.NewDigest(image+"@sha256:"+reviewHash(raw), name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	requireAnonymousGHCRDenial(t, ref)
	index, err := pkg.Index(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := index.IndexManifest()
	if err != nil || len(manifest.Manifests) != 1 {
		t.Fatal("expected one Maven platform")
	}
	child := manifest.Manifests[0]
	if child.Platform == nil || child.Platform.OS != "linux" || child.Platform.Architecture != "amd64" {
		t.Fatal("unexpected service platform")
	}
	img, err := index.Image(child.Digest)
	if err != nil {
		t.Fatal(err)
	}
	labels, err := verifiedImageLabels(img, "amd64", head)
	if err != nil || labels["org.opencontainers.image.ref.name"] != revision {
		t.Fatalf("service revision changed: %v", err)
	}
	checkReviewedJar(t, img)
	t.Logf("package=%d tag=%s index=%s child=%s", id, tag, ref, child.Digest)

	return ref, raw
}

func checkReviewedJar(t *testing.T, img v1.Image) {
	t.Helper()
	stream := mutate.Extract(img)
	defer closeHostedEvidence(t, stream)
	tree := tar.NewReader(io.LimitReader(stream, 2<<20))
	file, err := tree.Next()
	if err != nil || strings.TrimPrefix(file.Name, "/") != "service.jar" || file.Typeflag != tar.TypeReg || file.Size <= 0 || file.Size > 1<<20 {
		t.Fatal("expected bounded scratch service JAR")
	}
	raw, err := io.ReadAll(tree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tree.Next(); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected service filesystem entry")
	}
	jar, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(runtimeMember(t, jar, "se/digg/e2e/Greeting.class"), []byte(reviewedGreeting)) {
		t.Fatal("image did not contain reviewed class")
	}
}

func checkHostedContainerScans(t *testing.T, d *live.GitHubDriver, run live.RunResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 5*time.Minute)
	defer cancel()
	const ref = "refs/tags/" + hostedRequest
	for {
		items, err := d.ReleaseAnalyses(ctx, run.Repo, ref)
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		for _, a := range items {
			if !strings.HasPrefix(a.GetCategory(), "container-scan-") {
				continue
			}
			if id != 0 || a.GetID() <= 0 || a.GetCategory() != "container-scan-service-amd64" || a.GetRef() != ref ||
				a.GetCommitSHA() != run.HeadSHA || a.GetError() != "" {
				t.Fatal("unexpected, repeated or rejected container analysis")
			}
			id = a.GetID()
		}
		if id != 0 {
			t.Logf("Code Scanning analysis=%d ref=%s commit=%s", id, ref, run.HeadSHA)

			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("missing ingested service scan")
		case <-time.After(5 * time.Second):
		}
	}
}

func serviceLedger(t *testing.T, archive *zip.Reader, repository, final, service, tag string) (name.Digest, []byte, v1.Descriptor) {
	t.Helper()
	image := "ghcr.io/" + repository
	index := runtimeMember(t, archive, "dist/index-"+service+".json")
	digest := "sha256:" + reviewHash(index)
	ref, err := name.NewDigest(image+"@"+digest, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	var manifest v1.IndexManifest
	if json.Unmarshal(index, &manifest) != nil || manifest.SchemaVersion != 2 || len(manifest.Manifests) != 1 {
		t.Fatal("expected a single-platform service index")
	}
	child := manifest.Manifests[0]
	if child.Platform == nil || child.Platform.OS != "linux" || child.Platform.Architecture != "amd64" || child.Digest.Algorithm != "sha256" {
		t.Fatal("expected a pinned linux/amd64 manifest")
	}
	stem := service + "-" + strings.TrimPrefix(tag, "v") + "-" + final[:7] + "-analyzed-container-"
	bom, native := stem+"index-sbom.cyclonedx.json", stem+"linux-amd64-sbom.cyclonedx.json"
	indexBOM := runtimeMember(t, archive, "dist/"+bom)
	var ledger []struct {
		Role      string   `json:"role"`
		Ref       string   `json:"ref"`
		Digest    string   `json:"digest"`
		SBOM      string   `json:"sbom"`
		Kind      string   `json:"image_kind"`
		Final     string   `json:"final_tag"`
		Candidate string   `json:"candidate_tag"`
		Moving    []string `json:"moving_tags"`
		Hash      string   `json:"sbom_sha256"`
	}
	if json.Unmarshal(runtimeMember(t, archive, "dist/release-images.json"), &ledger) != nil || len(ledger) != 1 {
		t.Fatal("expected one service ledger entry")
	}
	e := ledger[0]
	if e.Role != service || e.Kind != "release" || e.Ref != ref.Name() || e.Digest != digest || e.Final != image+":"+tag ||
		e.Candidate != image+":staging-"+tag || !slices.Equal(e.Moving, []string{image + ":" + strings.TrimSuffix(tag, ".0"), image + ":v0"}) ||
		e.SBOM != "dist/"+bom || e.Hash != reviewHash(indexBOM) {
		t.Fatal("service checkpoint differs from the expected release, aliases, index or inventory")
	}
	statement := runtimeMember(t, archive, "dist/slsa-provenance.intoto.json")
	checkSource(t, statement, "https://github.com/"+repository, tag, final)
	var stmt struct {
		Type          string `json:"_type"`
		PredicateType string `json:"predicateType"`
		Subject       []struct {
			Name   string            `json:"name"`
			Digest map[string]string `json:"digest"`
		} `json:"subject"`
	}
	if json.Unmarshal(statement, &stmt) != nil || stmt.Type != "https://in-toto.io/Statement/v1" || stmt.PredicateType != "https://slsa.dev/provenance/v1" {
		t.Fatal("invalid internal provenance")
	}
	found := false
	for _, s := range stmt.Subject {
		if s.Name == e.Ref {
			if found || s.Digest["sha256"] != reviewHash(index) {
				t.Fatal("duplicate or inconsistent image subject")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("internal provenance omits service image")
	}
	checkServiceInventory(t, archive, indexBOM, native, ref, child)

	return ref, index, child
}

func checkServiceInventory(t *testing.T, archive *zip.Reader, bom []byte, native string, ref name.Digest, child v1.Descriptor) {
	t.Helper()
	data := hostedArchiveMember(t, archive, "dist/"+native, 32<<20)
	var header struct {
		BOMFormat   string `json:"bomFormat"`
		SpecVersion string `json:"specVersion"`
	}
	if json.Unmarshal(data, &header) != nil || header.BOMFormat != "CycloneDX" || header.SpecVersion == "" {
		t.Fatal("invalid native CycloneDX inventory")
	}
	image := ref.Context().Name()
	nativeRef := image + "@" + child.Digest.String()
	want := fmt.Sprintf(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,
		"metadata":{"component":{"type":"container","name":%q,"bom-ref":%q}},
		"components":[{"type":"container","name":%q,"bom-ref":%q,
		"properties":[{"name":"oci:platform","value":"linux/amd64"}],
		"externalReferences":[{"type":"bom","url":%q,"hashes":[{"alg":"SHA-256","content":%q}]}]}]}`,
		image, ref.Name(), nativeRef, nativeRef+"#linux/amd64", native, reviewHash(data))
	if !sameSnapshotJSON(bom, want) {
		t.Fatal("index inventory does not bind the native image and its inventory")
	}
}

func runtimeMember(t *testing.T, archive *zip.Reader, member string) []byte {
	t.Helper()

	return hostedArchiveMember(t, archive, member, 1<<20)
}

func hostedArchiveMember(t *testing.T, archive *zip.Reader, member string, limit uint32) []byte {
	t.Helper()
	var selected *zip.File
	for _, file := range archive.File {
		if file.Name == member {
			if selected != nil || !file.Mode().IsRegular() || file.UncompressedSize64 > uint64(limit) {
				t.Fatalf("invalid or duplicate runtime member %s", member)
			}
			selected = file
		}
	}
	if selected == nil {
		t.Fatalf("missing runtime member %s", member)
	}
	stream, err := selected.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeHostedEvidence(t, stream)
	data, err := io.ReadAll(io.LimitReader(stream, int64(limit)+1))
	if err != nil || int64(len(data)) > int64(limit) {
		t.Fatalf("cannot read bounded runtime member %s", member)
	}

	return data
}

func closeHostedEvidence(t *testing.T, resource io.Closer) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Fatal(err)
	}
}
