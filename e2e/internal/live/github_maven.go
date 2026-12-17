// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"regexp"

	"github.com/google/go-github/v91/github"
)

// MavenRelease is a read-only view of an independent public producer. Its
// retained checkpoint must be matched to Artifacts before opening the ZIP.
type MavenRelease struct {
	Run                   *github.WorkflowRun
	Release               *github.RepositoryRelease
	Tags                  map[string]string
	Main                  *github.Commit
	Source                map[string]string
	Workflow, Declaration string
	Artifacts             []*github.Artifact
}

var mavenScratch = regexp.MustCompile(`^fci-[a-z0-9][a-z0-9._-]*-(signed|unsigned|no-slsa|no-sbom)-[a-z0-9]{8}$`)

// GitHubMavenRelease reads the public producer's run, source and release inventory.
func (d *GitHubDriver) GitHubMavenRelease(ctx context.Context, repo Repo, id int64, tag string) (*MavenRelease, error) {
	if err := d.checkMavenProducer(ctx, repo, id); err != nil {
		return nil, err
	}
	run, err := d.mavenRun(ctx, repo, id)
	if err != nil {
		return nil, err
	}
	api := d.client.API()
	out := &MavenRelease{Run: run, Tags: make(map[string]string), Source: make(map[string]string)}
	if err = out.readSource(ctx, api, repo); err != nil {
		return nil, err
	}
	if err = out.readRelease(ctx, api, repo, tag); err != nil {
		return nil, err
	}
	if err = out.readInputs(ctx, api, repo); err != nil {
		return nil, err
	}
	items, resp, err := api.Actions.ListWorkflowRunArtifacts(ctx, repo.Owner, repo.Name, id, &github.ListOptions{PerPage: 100})
	if err != nil {
		return nil, err
	}
	if !completeGitHubArtifacts(items, resp) {
		return nil, fmt.Errorf("incomplete Maven artifacts: %w", ErrVerification)
	}
	out.Artifacts = items.Artifacts

	return out, nil
}

func (d *GitHubDriver) checkMavenProducer(ctx context.Context, repo Repo, id int64) error {
	if !d.approvedGitHubOwner(repo) ||
		!mavenScratch.MatchString(repo.Name) || repo.ID <= 0 || id <= 0 {
		return fmt.Errorf("invalid Maven producer coordinates: %w", ErrVerification)
	}

	return d.checkGitHubTarget(ctx, repo, "refs/heads/main", false)
}

func (d *GitHubDriver) mavenRun(ctx context.Context, repo Repo, id int64) (*github.WorkflowRun, error) {
	api := d.client.API()
	run, _, err := api.Actions.GetWorkflowRunByID(ctx, repo.Owner, repo.Name, id)
	if err != nil {
		return nil, err
	}
	for _, target := range []*github.Repository{run.GetRepository(), run.GetHeadRepository()} {
		if !matchesGitHubRepo(target, repo, githubTrialOrgID, false) {
			return nil, fmt.Errorf("unexpected Maven run repository: %w", ErrVerification)
		}
	}
	if run.GetID() != id || run.GetActor().GetID() != d.doc.Actor.ID || len(run.GetHeadSHA()) != 40 {
		return nil, fmt.Errorf("unexpected Maven run or actor: %w", ErrVerification)
	}

	return run, nil
}

func (out *MavenRelease) readSource(ctx context.Context, api *github.Client, repo Repo) error {
	head, _, err := api.Git.GetCommit(ctx, repo.Owner, repo.Name, out.Run.GetHeadSHA())
	if err != nil {
		return err
	}
	tree, _, err := api.Git.GetTree(ctx, repo.Owner, repo.Name, head.GetTree().GetSHA(), false)
	if err != nil {
		return err
	}
	for _, entry := range tree.Entries {
		out.Source[entry.GetPath()] = entry.GetSHA()
	}

	return nil
}

func (out *MavenRelease) readRelease(ctx context.Context, api *github.Client, repo Repo, tag string) error {
	release, _, err := api.Repositories.GetReleaseByTag(ctx, repo.Owner, repo.Name, tag)
	if err != nil {
		return err
	}
	out.Release = release
	tags, resp, err := api.Repositories.ListTags(ctx, repo.Owner, repo.Name, nil)
	if err != nil {
		return err
	}
	if resp.NextPage != 0 {
		return fmt.Errorf("incomplete Maven tags: %w", ErrVerification)
	}
	for _, t := range tags {
		out.Tags[t.GetName()] = t.GetCommit().GetSHA()
	}
	main, _, err := api.Git.GetRef(ctx, repo.Owner, repo.Name, "heads/main")
	if err != nil {
		return err
	}
	out.Main, _, err = api.Git.GetCommit(ctx, repo.Owner, repo.Name, main.GetObject().GetSHA())

	return err
}

func (out *MavenRelease) readInputs(ctx context.Context, api *github.Client, repo Repo) error {
	for path, dest := range map[string]*string{
		".github/workflows/release-workflow.yml": &out.Workflow,
		".forge-ci/artifacts.yml":                &out.Declaration,
	} {
		file, _, _, err := api.Repositories.GetContents(ctx, repo.Owner, repo.Name, path, &github.RepositoryContentGetOptions{Ref: out.Run.GetHeadSHA()})
		if err != nil {
			return err
		}
		if !githubSourceFileAt(file, path) || file.GetSize() > 64<<10 {
			return fmt.Errorf("invalid Maven input %s: %w", path, ErrVerification)
		}
		*dest, err = file.GetContent()
		if err != nil {
			return err
		}
	}

	return nil
}
