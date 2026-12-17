// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

const snapshotApp = "e2e-container-app"

type snapshotVariant struct {
	name, suffix string
}

func (v snapshotVariant) tag(head string) string {
	return "0.0.0" + v.suffix + strings.TrimPrefix(snapshotTag(head), "0.0.0")
}

func snapshotVariants(extra ...snapshotVariant) []snapshotVariant {
	return append([]snapshotVariant{{name: snapshotApp}}, extra...)
}

func snapshotOverlays(platforms string, extra ...snapshotVariant) map[string]string {
	var containers strings.Builder
	for _, v := range snapshotVariants(extra...) {
		fmt.Fprintf(&containers, `  - name: %s
    from: [%s]
    container-file: Containerfile
    context: .
    platforms: %s
`, v.name, snapshotApp, platforms)
		if v.suffix != "" {
			fmt.Fprintf(&containers, "    tag-suffix: %s\n", v.suffix)
		}
	}

	return map[string]string{
		"go.mod":  "module example.invalid/container\n\ngo 1.24\n",
		"main.go": "package main\nfunc main() {}\n",
		".forge-ci/artifacts.yml": fmt.Sprintf(`artifacts:
  - name: %s
    project-type: go
    working-directory: .
    config:
      build-mode: artifact-first
      main-package: .
      platforms: %s
containers:
%s
sign:
  method: sigstore
git-signing:
  method: ssh
`, snapshotApp, platforms, strings.TrimSuffix(containers.String(), "\n")),
	}
}

func snapshotTag(head string) string {
	return branchSnapshotTag("snapshot-check", head)
}

func branchSnapshotTag(branch, head string) string {
	hash := sha256.Sum256([]byte(branch))

	return fmt.Sprintf("0.0.0-%s-%x-%s-snapshot", branch, hash[:8], head[:7])
}

// Reconstruct the expected graph from the fixture, independent of the
// downloaded plan. The registry destination never comes from a job artifact.
func snapshotImagePlan(repo, head string, epoch int64, platforms []string, extra ...snapshotVariant) string {
	variants := snapshotVariants(extra...)
	builds := make([]string, 0, len(platforms)*len(variants))
	images := make([]string, 0, len(variants))
	for _, v := range variants {
		tag := v.tag(head)
		for _, platform := range platforms {
			builds = append(builds, fmt.Sprintf(`{"name":%q,"arch":%q,"image_repository":%q,"tag":%q,
			"container_file":"Containerfile","context":".","target":"","build_args":null,
			"required_artifacts":[{"name":%q,"artifact_name":"e2e-container-app-go-build-artifacts",
			"destination":"dist","project_type":"go"}]}`, v.name, strings.TrimPrefix(platform, "linux/"), repo, tag, snapshotApp))
		}
		images = append(images, fmt.Sprintf(`{"name":%q,"image_repository":%q,"tag":%q,"tag_suffix":%q,
		"platforms":%s,"scan":true,"severity":"CRITICAL","sbom":true,"provenance":false,"signing":"NONE"}`,
			v.name, repo, tag, v.suffix, labelsJSON(platforms)))
	}

	return fmt.Sprintf(`{"version":1,"enabled":true,"source_sha":%q,"source_branch":"snapshot-check",
		"base_version":"0.0.0","source_date_epoch":"%d","artifacts":[{"name":%q,"project_type":"go",
		"working_directory":".","sboms":"all","effective_sboms":["build","analyzed-artifact","analyzed-container"],
		"go_build_mode":"artifact-first","build_artifact_name":"e2e-container-app-go-build-artifacts",
		"build_sbom_artifact_name":"e2e-container-app-go-build-sbom",
		"go":{"main_package":".","platforms":%q,"build_mode":"artifact-first"}}],"tag":%q,
		"builds":[%s],"images":[%s]}`,
		head, epoch, snapshotApp, strings.Join(platforms, ","), snapshotTag(head), strings.Join(builds, ","), strings.Join(images, ","))
}

func checkSnapshotRegistry(repo name.Repository, head string, platforms []string, out live.SnapshotArtifacts, opts ...remote.Option) (string, error) {
	digests, err := checkSnapshotImages(repo, head, platforms, out, nil, opts...)

	return digests[snapshotApp], err
}

func checkSnapshotImages(repo name.Repository, head string, platforms []string, out live.SnapshotArtifacts, extra []snapshotVariant, opts ...remote.Option) (map[string]string, error) {
	if len(head) != 40 && len(head) != 64 || !sameSnapshotJSON(out.Plan, snapshotImagePlan(repo.Name(), head, out.Epoch, platforms, extra...)) {
		return nil, fmt.Errorf("unexpected frozen image plan: %w", live.ErrVerification)
	}
	allowed := map[string]string{}
	digests := map[string]string{}
	var receipts []string
	variants := snapshotVariants(extra...)
	for _, v := range variants {
		tag := v.tag(head)
		desc, err := remote.Get(repo.Tag(tag), opts...)
		if err != nil {
			return nil, err
		}
		digest := desc.Digest.String()
		digests[v.name] = digest
		receipts = append(receipts, fmt.Sprintf(`{"version":1,"source_sha":%q,"source_branch":"snapshot-check","name":%q,
		"image_repository":%q,"tag":%q,"digest":%q,"ref":%q,"platforms":%s}`,
			head, v.name, repo.Name(), tag, digest, repo.Name()+"@"+digest, labelsJSON(platforms)))
		index, err := remote.Index(repo.Digest(digest), opts...)
		if err != nil {
			return nil, err
		}
		title := ""
		if len(extra) > 0 {
			title = v.name
		}
		children, err := snapshotImageChildren(index, platforms, head, tag, title)
		if err != nil {
			return nil, err
		}
		maps.Copy(allowed, children)
		allowed[tag] = digest
	}
	if !sameSnapshotJSON(out.Receipts, "["+strings.Join(receipts, ",")+"]") {
		return nil, fmt.Errorf("snapshot receipt differs from source or registry: %w", live.ErrVerification)
	}
	tags, err := remote.List(repo, opts...)
	if err != nil {
		return nil, err
	}
	for _, v := range variants {
		if !slices.Contains(tags, v.tag(head)) {
			return nil, fmt.Errorf("missing snapshot tag for %s: %w", v.name, live.ErrVerification)
		}
	}
	for _, actual := range tags {
		if allowed[actual] == "" {
			return nil, fmt.Errorf("unexpected snapshot alias %q: %w", actual, live.ErrVerification)
		}
		current, err := remote.Head(repo.Tag(actual), opts...)
		if err != nil {
			return nil, err
		}
		if current.Digest.String() != allowed[actual] {
			return nil, fmt.Errorf("snapshot tag %q has wrong digest: %w", actual, live.ErrVerification)
		}
	}

	return digests, nil
}

func snapshotChildren(index v1.ImageIndex, platforms []string, head string) (map[string]string, error) {
	return snapshotImageChildren(index, platforms, head, snapshotTag(head), "")
}

func snapshotImageChildren(index v1.ImageIndex, platforms []string, head, baseTag, title string) (map[string]string, error) {
	manifest, err := index.IndexManifest()
	if err != nil {
		return nil, err
	}
	if len(manifest.Manifests) != len(platforms) {
		return nil, fmt.Errorf("unexpected snapshot platform count: %w", live.ErrVerification)
	}
	children := map[string]string{}
	for _, child := range manifest.Manifests {
		p := child.Platform
		if p == nil || !slices.Contains(platforms, p.OS+"/"+p.Architecture) {
			return nil, fmt.Errorf("unplanned snapshot platform: %w", live.ErrVerification)
		}
		tag := baseTag + "-" + p.Architecture
		if children[tag] != "" {
			return nil, fmt.Errorf("duplicate platform %s: %w", tag, live.ErrVerification)
		}
		image, err := index.Image(child.Digest)
		if err != nil {
			return nil, err
		}
		labels, err := verifiedImageLabels(image, p.Architecture, head)
		if err != nil {
			return nil, err
		}
		if labels["org.opencontainers.image.ref.name"] != "snapshot-check" ||
			title != "" && (labels["org.opencontainers.image.title"] != title || labels["org.opencontainers.image.version"] != baseTag) {
			return nil, fmt.Errorf("unexpected image identity for %s: %w", tag, live.ErrVerification)
		}
		children[tag] = child.Digest.String()
	}

	return children, nil
}

func checkSnapshotReceipt(publisher, collected []byte) error {
	return checkSnapshotReceiptAt(publisher, collected, 0, 1)
}

func checkSnapshotReceiptAt(publisher, collected []byte, index, count int) error {
	var receipts []json.RawMessage
	if json.Unmarshal(collected, &receipts) != nil || len(receipts) != count || !sameSnapshotJSON(publisher, string(receipts[index])) {
		return fmt.Errorf("publisher receipt differs from collector: %w", live.ErrVerification)
	}

	return nil
}

func snapshotEvidence(bundle []byte, gitlab bool, repo, head, digest string, platforms []string, receipts []byte) error {
	return (snapshotVariant{name: snapshotApp}).evidence(bundle, gitlab, repo, head, digest, platforms, receipts, 0, 1)
}

func (v snapshotVariant) evidence(bundle []byte, gitlab bool, repo, head, digest string, platforms []string, receipts []byte, index, count int) error {
	root := ""
	receipt := "snapshot-receipts/" + v.name + ".json"
	want := map[string]int64{}
	if gitlab {
		root = "snapshot-evidence/" + v.name + "/"
		want[receipt] = 1 << 20
	}
	record := root + v.name + "-dist/" + v.name + ".json"
	want[record] = 1 << 20
	optional := make([]string, 0, 2*len(platforms))
	for _, platform := range platforms {
		dir := root + v.name + "/" + strings.ReplaceAll(platform, "/", "-") + "/"
		want[dir+"trivy.json"] = 16 << 20
		want[dir+"sbom.cyclonedx.json"] = 16 << 20
		for _, name := range []string{"trivy.sarif", "gitlab.json"} {
			want[dir+name] = 8 << 20
			optional = append(optional, dir+name)
		}
	}
	files, err := live.ReadArtifactZip(bundle, "", want, 64<<20, optional...)
	if err != nil {
		return err
	}
	if gitlab {
		if err := checkSnapshotReceiptAt(files[receipt], receipts, index, count); err != nil {
			return err
		}
	}
	meta := fmt.Sprintf(`{"tag":%q,"digest":%q,"ref":%q}`, repo+":"+v.tag(head), digest, repo+"@"+digest)
	if !sameSnapshotJSON(files[record], meta) {
		return fmt.Errorf("snapshot scan metadata differs from registry: %w", live.ErrVerification)
	}
	for _, platform := range platforms {
		dir := root + v.name + "/" + strings.ReplaceAll(platform, "/", "-") + "/"
		if err := snapshotReports(files[dir+"trivy.json"], files[dir+"sbom.cyclonedx.json"]); err != nil {
			return fmt.Errorf("%s: %w", platform, err)
		}
	}

	return nil
}

func snapshotReports(scan, sbom []byte) error {
	var report struct {
		SchemaVersion int `json:"SchemaVersion"`
	}
	if json.Unmarshal(scan, &report) != nil || report.SchemaVersion < 1 {
		return fmt.Errorf("invalid Trivy report: %w", live.ErrVerification)
	}
	var doc struct {
		BomFormat   string `json:"bomFormat"`
		SpecVersion string `json:"specVersion"`
		Version     int    `json:"version"`
	}
	if json.Unmarshal(sbom, &doc) != nil || doc.BomFormat != "CycloneDX" || doc.SpecVersion == "" || doc.Version < 1 {
		return fmt.Errorf("invalid CycloneDX document: %w", live.ErrVerification)
	}

	return nil
}

func TestOfflineSnapshotEvidence(t *testing.T) {
	head := strings.Repeat("a", 40)
	digest := "sha256:" + strings.Repeat("b", 64)
	const repo = "registry.example.org/account/project"
	const dir = snapshotApp + "/linux-amd64/"
	files := map[string][]byte{
		snapshotApp + "-dist/" + snapshotApp + ".json": []byte(fmt.Sprintf(`{"tag":%q,"digest":%q,"ref":%q}`, repo+":"+snapshotTag(head), digest, repo+"@"+digest)),
		dir + "trivy.json":          []byte(`{"SchemaVersion":2}`),
		dir + "sbom.cyclonedx.json": []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1}`),
	}
	check := func() error {
		return snapshotEvidence(artifactZip(t, files, ""), false, repo, head, digest, []string{"linux/amd64"}, nil)
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	t.Run("GitLab publisher receipt", func(t *testing.T) {
		const receipt = "snapshot-receipts/" + snapshotApp + ".json"
		bundle := map[string][]byte{receipt: []byte(fmt.Sprintf(`{"digest":%q}`, digest))}
		for path, data := range files {
			bundle["snapshot-evidence/"+snapshotApp+"/"+path] = data
		}
		collected := []byte(fmt.Sprintf(`[{"digest": %q}]`, digest))
		verify := func() error {
			return snapshotEvidence(artifactZip(t, bundle, ""), true, repo, head, digest, []string{"linux/amd64"}, collected)
		}
		if err := verify(); err != nil {
			t.Fatal(err)
		}
		bundle[receipt] = []byte(`{"digest":"different"}`)
		if verify() == nil {
			t.Error("accepted a publisher receipt that differs from the collector")
		}
	})
	for file, original := range files {
		files[file] = []byte("{}")
		if check() == nil {
			t.Errorf("accepted empty %s", file)
		}
		files[file] = original
	}
	files[snapshotApp+"/linux-arm64/trivy.json"] = files[dir+"trivy.json"]
	if check() == nil {
		t.Error("accepted evidence from an unplanned platform")
	}
}

func TestOfflineSnapshotIdentity(t *testing.T) {
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	repo, err := name.NewRepository(server.Listener.Addr().String()+"/scratch/snapshot", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	platforms := []string{"linux/amd64", "linux/arm64"}
	var index v1.ImageIndex = empty.Index
	for _, arch := range []string{"amd64", "arm64"} {
		cfg := &v1.ConfigFile{OS: "linux", Architecture: arch, Config: v1.Config{Labels: map[string]string{
			"org.opencontainers.image.revision": head, "org.opencontainers.image.ref.name": "snapshot-check",
		}}}
		img, buildErr := mutate.ConfigFile(empty.Image, cfg)
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		index = mutate.AppendManifests(index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: cfg.Platform()}})
	}
	tag := "0.0.0-snapshot-check-c6eb16d0a31c8827-aaaaaaa-snapshot"
	if err = remote.WriteIndex(repo.Tag(tag), index); err != nil {
		t.Fatal(err)
	}
	digest, err := index.Digest()
	if err != nil {
		t.Fatal(err)
	}
	out := live.SnapshotArtifacts{Epoch: 123, Plan: []byte(snapshotImagePlan(repo.Name(), head, 123, platforms)),
		Receipts: []byte(fmt.Sprintf(`[{"version":1,"name":"e2e-container-app","source_sha":%q,"source_branch":"snapshot-check",
		"tag":%q,"image_repository":%q,"digest":%q,"ref":%q,"platforms":["linux/amd64","linux/arm64"]}]`, head, tag, repo.Name(), digest.String(), repo.Name()+"@"+digest.String()))}
	if _, err = checkSnapshotRegistry(repo, head, platforms, out); err != nil {
		t.Fatal(err)
	}
	t.Run("substitutions", func(t *testing.T) {
		other := head[:7] + strings.Repeat("b", 33)
		for from, to := range map[string]string{
			head: other, digest.String(): "sha256:" + strings.Repeat("f", 64),
			repo.Name(): "example.invalid/other/project",
		} {
			bad := out
			bad.Receipts = []byte(strings.ReplaceAll(string(out.Receipts), from, to))
			if _, checkErr := checkSnapshotRegistry(repo, head, platforms, bad); checkErr == nil {
				t.Errorf("accepted receipt substituting %q", from)
			}
		}
		if _, checkErr := snapshotChildren(index, platforms[:1], head); checkErr == nil {
			t.Error("accepted extra image platform")
		}
		if _, checkErr := snapshotChildren(index, platforms, other); checkErr == nil {
			t.Error("accepted stale image revision labels")
		}
	})
	if err = remote.WriteIndex(repo.Tag("canary"), index); err != nil {
		t.Fatal(err)
	}
	if _, err = checkSnapshotRegistry(repo, head, platforms, out); err == nil {
		t.Fatal("accepted unrelated registry alias")
	}
}
