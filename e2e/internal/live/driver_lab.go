// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

// labDriver keeps the contract's session, endpoint and authorized client together.
type labDriver struct {
	session  *labclient.Session
	endpoint labcontract.Endpoint
	client   labHTTP
}

const releaseSSHSigningKey = "RELEASE_SSH_SIGNING_KEY"

// NewLabDriver binds to the exact selected endpoint, even when several share a forge.
func NewLabDriver(session *labclient.Session, ep labcontract.Endpoint) (ForgeDriver, error) {
	client, err := session.Client(ep)
	if err != nil {
		return nil, fmt.Errorf("build %s client: %w", ep.Name, err)
	}

	base := labDriver{session: session, endpoint: ep, client: client}
	switch ep.Forge {
	case labcontract.Forgejo:
		return &ForgejoDriver{base}, nil
	case labcontract.GitLab:
		return &GitLabDriver{base}, nil
	default:
		return nil, fmt.Errorf("unsupported endpoint %s (%s): %w", ep.Name, ep.Forge, ErrVerification)
	}
}

func (d *labDriver) Endpoint() labcontract.Endpoint { return d.endpoint }

func (d *labDriver) Name() string { return string(d.endpoint.Forge) }

func (d *labDriver) Preflight(ctx context.Context) error {
	var user struct {
		ID       int64  `json:"id"`
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	if err := labGetJSON(ctx, d.client, strings.TrimRight(d.endpoint.APIBaseURL, "/")+"/user", &user); err != nil {
		return err
	}
	login := user.Login
	if d.endpoint.Forge == labcontract.GitLab {
		login = user.Username
	}
	if user.ID <= 0 || login == "" || login != d.endpoint.Credential.Username {
		return fmt.Errorf("%s: authenticated user differs from target: %w", d.endpoint.Name, ErrVerification)
	}

	return nil
}

func (d *labDriver) CreateScratchRepo(ctx context.Context, label string, opts RepoOpts) (Repo, error) {
	if opts.ObjectFormat != "" && !supportedFormat(opts.ObjectFormat) {
		return Repo{}, ErrMissingInput
	}
	vis := labclient.Public
	if opts.Private {
		vis = labclient.Private
	}

	handle, err := d.session.NewRepositoryWithFormat(ctx, d.endpoint, label, vis, opts.ObjectFormat)
	if err != nil {
		return Repo{}, fmt.Errorf("create %s scratch repo %q: %w", d.endpoint.Name, label, discardScratchRepo(ctx, handle, err))
	}

	repo := scratchRepo(handle)
	repo.ObjectFormat = opts.ObjectFormat

	return repo, nil
}

// Creation can fail after the forge confirms identity but rejects a setting.
// Never adopt a repository by name when creation was uncertain.
func discardScratchRepo(ctx context.Context, handle *labclient.Repository, cause error) error {
	if handle == nil {
		return cause
	}
	clean, cancel := lanetime.CleanupContext(ctx, 2*time.Minute)
	defer cancel()

	return errors.Join(cause, handle.Delete(clean))
}

func (d *labDriver) Cleanup(ctx context.Context, repo Repo) error {
	handle, err := d.repositoryHandle(repo)
	if err != nil {
		return err
	}

	return handle.Delete(ctx)
}

// Both lab forges expose branch names and commit IDs on their list endpoints.
func (d *labDriver) branchHeads(ctx context.Context, endpoint string) (map[string]string, error) {
	var branches []struct {
		Name   string
		Commit struct{ ID string }
	}
	if err := labGetJSON(ctx, d.client, endpoint, &branches); err != nil {
		return nil, err
	}
	if branches == nil {
		return nil, ErrVerification
	}
	actual := make(map[string]string)
	for _, branch := range branches {
		if branch.Name == "" || branch.Commit.ID == "" || actual[branch.Name] != "" {
			return nil, ErrVerification
		}
		actual[branch.Name] = branch.Commit.ID
	}

	return actual, nil
}

// Retry observations only, never writes with an uncertain response.
func observeLab(ctx context.Context, probe func() (bool, error)) error {
	for {
		done, err := probe()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Git push can finish before the API indexes a new branch.
func (d *labDriver) waitForBranches(ctx context.Context, endpoint string, pr pushedPR) error {
	return d.waitForHeads(ctx, endpoint, map[string]string{pr.head: pr.headSHA, pr.base: pr.baseSHA})
}

func (d *labDriver) waitForHeads(ctx context.Context, endpoint string, want map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		actual, err := d.branchHeads(ctx, endpoint)
		if err != nil {
			return err
		}
		for branch, sha := range actual {
			if want[branch] != sha {
				return fmt.Errorf("unexpected branch %s at %s: %w", branch, sha, ErrVerification)
			}
		}
		if len(actual) == len(want) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for pushed branches %v; observed %v: %w", want, actual, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (d *labDriver) git(ctx context.Context, dir string, args ...string) error {
	cmd, err := d.session.Git(ctx, d.endpoint, dir, args...)
	if err != nil {
		return err
	}

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s git %s: %w\n%s", d.endpoint.Name, strings.Join(args, " "), err, string(out))
	}

	return nil
}

func (d *labDriver) repositoryHandle(repo Repo) (*labclient.Repository, error) {
	if scratch, ok := repo.Handle.(*labScratch); ok {
		repo.Handle = scratch.repo.Handle
	}
	handle, ok := repo.Handle.(*labclient.Repository)
	if !ok || handle == nil || handle.ID() != repo.ID || handle.CloneURL() != d.endpoint.CloneURL(repo.Owner, repo.Name) {
		return nil, fmt.Errorf("%s scratch repository handle mismatch: %w", d.endpoint.Name, ErrVerification)
	}

	return handle, nil
}

func scratchRepo(handle *labclient.Repository) Repo {
	return Repo{Owner: handle.Owner(), Name: handle.Name(), ID: handle.ID(), CloneURL: handle.CloneURL(), Handle: handle}
}
