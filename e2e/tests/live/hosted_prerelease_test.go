// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestGitHubRelease_PrereleaseAPI(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		driver := openGitHubDriver(t)
		binary := buildLabCLI(t)
		for _, visibility := range []string{"public", "private"} {
			t.Run(liveCase(t, visibility), func(t *testing.T) {
				githubPrerelease(t, driver, binary, visibility == "private")
			})
		}
	})
}

func githubPrerelease(t *testing.T, driver *live.GitHubDriver, binary string, private bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 5*time.Minute)
	defer cancel()
	repo := live.NewScratchRepo(ctx, t, driver, "beta", live.RepoOpts{Private: private})
	const tag = "v0.0.1-beta.2"
	head, pushErr := driver.PushTree(ctx, repo, t.TempDir(), live.Trigger{
		Kind: live.TriggerTag, Tag: tag, Overlays: map[string]string{"fixture.txt": "fixture\n"},
	})
	if pushErr != nil {
		t.Fatal(pushErr)
	}
	tagObject, tagErr := driver.GitHubReleaseTag(ctx, repo, tag, head)
	if tagErr != nil {
		t.Fatal(tagErr)
	}
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const original = "original\n"
	write("asset.txt", original)
	write("notes.md", "beta notes\n")
	publish := func(refusal string, policy ...string) {
		t.Helper()
		args := []string{"--tag", tag, "--release-name", "Beta fixture", "--draft=false", "--release-notes-file", "notes.md", "--asset", "asset.txt"}
		if err := driver.PublishGitHub(ctx, repo, private, binary, dir, refusal, slices.Concat(args, policy)...); err != nil {
			t.Fatal(err)
		}
		if got, refErr := driver.GitHubReleaseTag(ctx, repo, tag, head); refErr != nil || got != tagObject {
			t.Fatalf("prerelease changed main or the annotated tag: got %s, want %s: %v", got, tagObject, refErr)
		}
	}
	publish("release tag must be stable vMAJOR.MINOR.PATCH under release-policy stable")
	if releases, err := driver.GitHubReleases(ctx, repo, tag, head); err != nil || len(releases) != 0 {
		t.Fatalf("expected no releases after default refusal: %v", err)
	}
	const beta = "--release-policy=stable-prerelease"
	publish("", beta)
	identity := readBeta(t, ctx, driver, repo, tag, head)
	publish("", beta)
	if readBeta(t, ctx, driver, repo, tag, head) != identity {
		t.Fatal("identical retry replaced release or asset")
	}
	write("asset.txt", "modified\n")
	publish(`asset "asset.txt" does not match requested size and digest`, beta)
	if readBeta(t, ctx, driver, repo, tag, head) != identity {
		t.Fatal("refused retry replaced release or asset")
	}
	body, err := driver.GitHubAsset(ctx, repo, identity.asset, private)
	if err != nil || string(body) != original {
		t.Fatalf("expected original asset after rejected retry: %v", err)
	}
	t.Logf("%s/%s id=%d head=%s tag=%s release=%d asset=%d", repo.Owner, repo.Name, repo.ID, head, tagObject, identity.release, identity.asset)
}

type betaIDs struct{ release, asset int64 }

func readBeta(t *testing.T, ctx context.Context, driver *live.GitHubDriver, repo live.Repo, tag, head string) betaIDs {
	t.Helper()
	releases, err := driver.GitHubReleases(ctx, repo, tag, head)
	if err != nil || len(releases) != 1 {
		t.Fatalf("expected one prerelease: %v", err)
	}
	r := releases[0]
	if r.GetID() <= 0 || r.GetTagName() != tag || r.GetName() != "Beta fixture" || strings.TrimSpace(r.GetBody()) != "beta notes" ||
		!r.GetPrerelease() || r.GetDraft() || r.GetPublishedAt().IsZero() || len(r.Assets) != 1 {
		t.Fatal("unexpected beta metadata or asset inventory")
	}
	asset := r.Assets[0]
	if asset.GetID() <= 0 || asset.GetName() != "asset.txt" || asset.GetState() != "uploaded" {
		t.Fatal("unexpected beta asset")
	}

	return betaIDs{r.GetID(), asset.GetID()}
}
