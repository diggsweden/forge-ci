// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	gogithub "github.com/google/go-github/v91/github"

	"github.com/diggsweden/forge-ci/internal/adapters/httpretry"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/lender"
	"github.com/diggsweden/forge-ci/internal/runcontext"
)

// lenderWorkflowFile is the workflow a lender repository holds, by
// convention: examples/runner-lender/github-actions/lend-runner.yml copied with the
// installation's literals.
const lenderWorkflowFile = "lend-runner.yml"

// Lender starts an ephemeral runner by dispatching the lender repository's
// workflow on GitHub. The job that dispatches it runs on another forge, so
// nothing here reads the runner's environment: the API root is GitHub's
// unless the operator names an enterprise server, and the token is the one
// the operator supplied for exactly this purpose. $GITHUB_API_URL on a
// Forgejo runner is Forgejo's own API and must not be consulted.
type Lender struct {
	// Owner and Repository name the lender repository.
	Owner      string
	Repository string
	// Ref is the branch the workflow is dispatched on.
	Ref string
	// APIBase overrides https://api.github.com for an enterprise server.
	APIBase string
	// Token may start workflows in the lender repository and nothing else.
	Token runcontext.Credential
	// HTTPClient overrides the retry-wrapped default; tests inject one.
	HTTPClient *http.Client
}

// Name identifies the lender in summaries and errors.
func (l *Lender) Name() string {
	return "github:" + l.Owner + "/" + l.Repository
}

// Request dispatches lend-runner.yml with the platform and the wait as its
// inputs. A Linux platform goes as the bare architecture, the one input
// every lend-runner.yml takes; any other goes as the platform, which a
// lend-runner.yml older than macOS lending refuses. It returns once GitHub
// has accepted the dispatch; the runner the workflow starts registers with
// the orchestrating forge on its own.
func (l *Lender) Request(ctx context.Context, req lender.Request) (lender.Dispatch, error) {
	base := l.apiBase()

	root, err := url.Parse(base + "/")
	if err != nil || root.Scheme != httpsScheme || root.Hostname() == "" || root.User != nil || root.RawQuery != "" || root.ForceQuery || root.Fragment != "" {
		return lender.Dispatch{}, fmt.Errorf("lender API URL must be an absolute HTTPS URL without credentials, query or fragment: %w", errs.ErrUsage)
	}

	token := l.Token.For(base)
	if token == "" {
		return lender.Dispatch{}, fmt.Errorf("no token may be sent to %s: pass the lender's token with --token-file, a runner-issued token stays with its own forge: %w", base, errs.ErrUsage)
	}

	client, err := l.client(root, token)
	if err != nil {
		return lender.Dispatch{}, fmt.Errorf("configure lender GitHub client: %w", err)
	}

	inputs := map[string]any{"ttl-minutes": strconv.Itoa(int(req.TTL / time.Minute))}
	if req.Platform.IsLinux() {
		inputs["arch"] = req.Platform.Arch
	} else {
		inputs["platform"] = req.Platform.String()
	}

	event := gogithub.CreateWorkflowDispatchEventRequest{Ref: l.Ref, Inputs: inputs}
	if base != defaultAPIBase {
		// Keep the existing dispatch contract on enterprise servers. Older
		// versions may not accept a request for run details.
		_, _, err := client.Actions.CreateWorkflowDispatchEventByFileName(ctx, l.Owner, l.Repository, lenderWorkflowFile, event)

		return lender.Dispatch{}, classifyDispatchError(err, l.Owner+"/"+l.Repository, l.Ref, req.Platform)
	}

	event.ReturnRunDetails = new(true)

	details, _, err := client.Actions.CreateWorkflowDispatchEventByFileName(ctx, l.Owner, l.Repository, lenderWorkflowFile, event)
	if err != nil {
		return lender.Dispatch{}, classifyDispatchError(err, l.Owner+"/"+l.Repository, l.Ref, req.Platform)
	}

	return lender.Dispatch{RunID: details.GetWorkflowRunID()}, nil
}

func (l *Lender) apiBase() string {
	if base := strings.TrimRight(strings.TrimSpace(l.APIBase), "/"); base != "" {
		return base
	}

	return defaultAPIBase
}

func (l *Lender) client(root *url.URL, token string) (*gogithub.Client, error) {
	httpClient := l.HTTPClient
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}

	opts := []gogithub.ClientOptionsFunc{
		gogithub.WithHTTPClient(httpretry.SameAuthority(httpClient, "GitHub")),
		gogithub.WithAuthToken(token),
	}

	if root.String() != defaultAPIBase+"/" {
		baseStr := root.String()
		uploadStr := githubUploadURL(root).String()
		opts = append(opts, gogithub.WithURLs(&baseStr, &uploadStr))
	}

	return gogithub.NewClient(opts...)
}

// classifyDispatchError names the answers the generic classifier reads
// wrong for a dispatch: GitHub answers 404 both for a repository the token
// cannot see and for a workflow file or branch that does not exist, and 422
// for a platform input the lender's lend-runner.yml does not declare.
func classifyDispatchError(err error, repository, ref string, platform lender.Platform) error {
	if err == nil {
		return nil
	}

	var resp *gogithub.ErrorResponse
	if errors.As(err, &resp) && resp.Response != nil && resp.Response.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GitHub finds no %s on branch %s of %s, or the token cannot see that repository: %w", lenderWorkflowFile, ref, repository, errs.ErrMissingInput)
	}

	if !platform.IsLinux() && errors.As(err, &resp) && resp.Response != nil && resp.Response.StatusCode == http.StatusUnprocessableEntity {
		return fmt.Errorf("%s of %s refused a %s request; a %s without the platform input predates lending other machines than Linux: update it from examples/runner-lender/github-actions/lend-runner.yml (%s): %w",
			lenderWorkflowFile, repository, platform, lenderWorkflowFile, resp.Message, errs.ErrValidation)
	}

	return classifyGitHubError(err)
}
