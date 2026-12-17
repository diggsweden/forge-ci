// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
)

const baseInventory = "image-inventory.json"

func TestRelease_BaseGraph(t *testing.T) {
	runRelease(t, releaseCase{label: "base-graph", kind: "base", fixture: "base-images", verify: verifyBaseGraph})
}

func prepareBaseGraph(t *testing.T, layer live.PublishedLayer, files map[string]string) {
	t.Helper()
	const example = "examples/base-images/"
	files[".forge-ci/artifacts.yml"] = layerFile(t, layer, example+"artifacts.yml")
	files["base-plan.sh"] = layerFile(t, layer, example+"base-plan.sh")
	for _, script := range []string{"check-release.sh", "build-release.sh"} {
		files[".gitlab/"+script] = layerFile(t, layer, example+"gitlab/"+script)
	}
	for _, flavor := range []string{"base", "tools", "debug"} {
		for _, file := range []string{"Containerfile", flavor + ".txt"} {
			path := "images/" + flavor + "/" + file
			files[path] = layerFile(t, layer, example+path)
		}
	}
}

func basePackageName(repo live.Repo) string {
	return strings.ToLower(repo.Name) + "-base"
}

func prepareBasePublisher(ctx context.Context, t *testing.T, d *live.ForgejoDriver, repo live.Repo) live.PackageInventory {
	t.Helper()
	api, err := url.Parse(d.Endpoint().APIBaseURL)
	if err != nil || api.Host != registryHost(t, d) {
		t.Fatal("disposable bases require a same-host Forgejo registry")
	}
	before := guardImageNames(ctx, t, d, repo, imagePackageNames{basePackageName(repo)})
	if _, err := d.ConfigurePackagePublisher(ctx, repo, requiredEnv(t, "PACKAGE_PUBLISHER"), "RELEASE_REGISTRY_TOKEN"); err != nil {
		t.Fatal(err)
	}
	// Read back anonymously. A missing config can fall back to Podman auth.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"auths":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", dir)

	return before
}

func baseRepository(t *testing.T, d live.ForgeDriver, repo live.Repo) string {
	t.Helper()
	path := repo.Owner + "/" + basePackageName(repo)
	if d.Name() == "gitlab" {
		path = repo.PublicationProject + "/" + repo.Name + "/bases"
	}

	return registryHost(t, d) + "/" + strings.ToLower(path)
}

func verifyBaseGraph(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, dir string) {
	t.Helper()
	verifiedBases(ctx, t, d, run, dir)
}

func verifiedBases(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, dir string) map[string]string {
	t.Helper()
	mirror := t.TempDir()
	git := fixtureGit(ctx, t, d, mirror)
	git("clone", "--mirror", run.Repo.CloneURL, ".")
	prepared := git("rev-parse", "refs/tags/"+run.Release.TagName+"^{commit}")
	if git("rev-parse", "refs/heads/main") != prepared || git("show", "-s", "--format=%P", prepared) != run.HeadSHA {
		t.Fatal("release tag and main must identify the prepared commit directly after the requested revision")
	}
	// Read the already verified file, never a second download by mutable URL.
	body, err := os.ReadFile(filepath.Join(dir, baseInventory))
	if err != nil {
		t.Fatal(err)
	}
	repository := baseRepository(t, d, run.Repo)
	inputs := baseInputs(ctx, t, mirror, prepared)
	refs, err := baseRefs(body, d.Name(), repository, inputs)
	if err != nil {
		t.Fatal(err)
	}
	for _, flavor := range slices.Sorted(maps.Keys(refs)) {
		tag := repository + ":" + inputs[flavor] + "-" + flavor
		got, err := live.ResolveOCIDigest(ctx, tag, registryOptions(ctx)...)
		if err != nil || refs[flavor] != repository+"@"+got {
			t.Fatalf("%s serves %s, expected %s: %v", tag, got, refs[flavor], err)
		}
		if err = live.VerifyCosignImage(ctx, refs[flavor], requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")); err != nil {
			t.Fatal(err)
		}
		t.Logf("prepared=%s tag=%s verified=%s", prepared, tag, refs[flavor])
	}

	return refs
}

// Independently reproduce the example's sha256sum stream from Git blobs.
// No planner or other script from the consumer runs on the controller.
func baseInputs(ctx context.Context, t *testing.T, dir, commit string) map[string]string {
	t.Helper()
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}

		return out
	}
	paths := strings.Split(string(git("ls-tree", "-rz", "--name-only", commit, "--", "base-plan.sh", "images")), "\x00")
	if !slices.Contains(paths, "base-plan.sh") || !slices.Contains(paths, "images/base/Containerfile") {
		t.Fatal("missing prepared base graph")
	}
	slices.Sort(paths)
	input := func(flavor, parent string) string {
		sum := sha256.New()
		for _, file := range paths {
			if strings.HasPrefix(file, "images/"+flavor+"/") {
				_, _ = fmt.Fprintf(sum, "%x  %s\n", sha256.Sum256(git("show", commit+":"+file)), file)
			}
		}
		_, _ = fmt.Fprintf(sum, "%s\nlinux/amd64\n", parent)

		return hex.EncodeToString(sum.Sum(nil))
	}
	ids := map[string]string{"base": input("base", "")}
	for _, file := range paths {
		parts := strings.Split(file, "/")
		if len(parts) == 3 && parts[0] == "images" && parts[2] == "Containerfile" && parts[1] != "base" {
			ids[parts[1]] = input(parts[1], ids["base"])
		}
	}

	return ids
}

type baseEntry struct {
	Flavor string `json:"flavor"`
	Ref    string `json:"ref"`
	ID     string `json:"base_input_id"`
}

func baseEntries(body []byte, forge string) ([]baseEntry, error) {
	var entries []baseEntry
	switch forge {
	case "forgejo":
		var stages map[string][]baseEntry
		if err := json.Unmarshal(body, &stages); err != nil {
			return nil, err
		}
		for _, stage := range stages {
			entries = append(entries, stage...)
		}
	case "gitlab":
		var bases map[string]struct {
			Ref string `json:"ref"`
			ID  string `json:"input_id"`
		}
		if err := json.Unmarshal(body, &bases); err != nil {
			return nil, err
		}
		for flavor, base := range bases {
			entries = append(entries, baseEntry{flavor, base.Ref, base.ID})
		}
	default:
		return nil, live.ErrUnsupported
	}

	return entries, nil
}

func baseRefs(body []byte, forge, repository string, inputs map[string]string) (map[string]string, error) {
	entries, err := baseEntries(body, forge)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 || len(entries) != len(inputs) {
		return nil, fmt.Errorf("got %d base images, expected %d: %w", len(entries), len(inputs), live.ErrVerification)
	}
	refs := map[string]string{}
	for _, entry := range entries {
		id, declared := inputs[entry.Flavor]
		if !declared || refs[entry.Flavor] != "" || entry.ID != id {
			return nil, fmt.Errorf("undeclared, duplicate or wrong input for %q: %w", entry.Flavor, live.ErrVerification)
		}
		ref, err := name.NewDigest(entry.Ref, name.StrictValidation)
		if err != nil || ref.Context().Name() != repository || entry.Ref != repository+"@"+ref.DigestStr() {
			return nil, fmt.Errorf("invalid digest reference %q for %s: %w", entry.Ref, entry.Flavor, live.ErrVerification)
		}
		refs[entry.Flavor] = entry.Ref
	}

	return refs, nil
}

func TestOfflineBaseInventory(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	files := map[string]string{}
	prepareBaseGraph(t, live.PublishedLayer{SHA: "HEAD"}, files)
	dir := t.TempDir()
	for file, body := range files {
		path := filepath.Join(dir, file)
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init"}, {"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--no-gpg-sign", "-m", "fixture"}} {
		cmd := exec.CommandContext(workContext(t), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	inputs := baseInputs(workContext(t), t, dir, "HEAD")
	const repo = "registry.invalid/lab/bases"
	rows, fields := make([]string, 0, 3), make([]string, 0, 3)
	for _, flavor := range []string{"base", "tools", "debug"} {
		args := []string{"base-plan.sh", flavor, repo}
		if flavor != "base" {
			args = append(args, repo+"@sha256:"+strings.Repeat("a", 64), inputs["base"])
		}
		cmd := exec.CommandContext(workContext(t), "bash", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "RELEASE_PLATFORMS=linux/amd64")
		out, err := cmd.Output()
		if err != nil || !strings.Contains(string(out), `"base-input-id":"`+inputs[flavor]+`"`) {
			t.Fatalf("input mismatch for %s: %v: %s", flavor, err, out)
		}
		ref := fmt.Sprintf("%s@sha256:%x", repo, sha256.Sum256([]byte(flavor)))
		rows = append(rows, fmt.Sprintf(`{"flavor":%q,"base_input_id":%q,"ref":%q}`, flavor, inputs[flavor], ref))
		fields = append(fields, fmt.Sprintf(`%q:{"input_id":%q,"ref":%q}`, flavor, inputs[flavor], ref))
	}
	forgejo := `{"base":[` + rows[0] + `],"flavors":[` + strings.Join(rows[1:], ",") + `]}`
	gitlab := `{` + strings.Join(fields, ",") + `}`
	checkBaseCases(t, repo, inputs, forgejo, gitlab)
}

func checkBaseCases(t *testing.T, repo string, inputs map[string]string, forgejo, gitlab string) {
	t.Helper()
	for forge, body := range map[string]string{"forgejo": forgejo, "gitlab": gitlab} {
		refs, err := baseRefs([]byte(body), forge, repo, inputs)
		if err != nil || len(refs) != 3 {
			t.Fatalf("%s: %v", forge, err)
		}
		for label, bad := range map[string]string{
			"duplicate":      strings.ReplaceAll(body, `"tools"`, `"debug"`),
			"extra":          strings.ReplaceAll(body, `"tools"`, `"other"`),
			"missing":        `{}`,
			"malformed":      `{`,
			"foreign":        strings.Replace(body, repo, repo+"-other", 1),
			"tagged":         strings.Replace(body, refs["base"], repo+":latest", 1),
			"tag and digest": strings.Replace(body, repo, repo+":latest", 1),
			"missing ID":     strings.Replace(body, inputs["base"], "", 1),
			"wrong ID":       strings.Replace(body, inputs["base"], inputs["tools"], 1),
		} {
			if _, err := baseRefs([]byte(bad), forge, repo, inputs); err == nil {
				t.Errorf("%s accepted %s", forge, label)
			}
		}
	}
}
