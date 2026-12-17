// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	sdk "github.com/google/go-github/v91/github"

	hostedworkflow "github.com/diggsweden/forge-ci/examples/hosted-build/github-actions"
)

func TestHostedSmokeTargetsAgreeWithBundledWorkflow(t *testing.T) {
	var workflow struct {
		On struct {
			Dispatch struct {
				Inputs map[string]struct{ Options []string } `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Jobs map[string]struct {
			RunsOn string `yaml:"runs-on"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(hostedworkflow.Smoke()), &workflow); err != nil {
		t.Fatal(err)
	}

	options := workflow.On.Dispatch.Inputs["target"].Options

	labels, ok := strings.CutPrefix(workflow.Jobs["smoke"].RunsOn, "${{ fromJSON('")
	if !ok {
		t.Fatal("bundled workflow must select an explicit runner mapping")
	}

	labels, ok = strings.CutSuffix(labels, "')[inputs.target] }}")

	var mapping map[string]string
	if !ok || json.Unmarshal([]byte(labels), &mapping) != nil || len(mapping) != len(hostedSmokeTargets) || len(options) != len(hostedSmokeTargets) {
		t.Fatal("bundled runner mapping and dispatch options must cover the approved targets exactly")
	}

	for target, profile := range hostedSmokeTargets {
		if !slices.Contains(options, target) || mapping[target] != profile.label {
			t.Errorf("bundled workflow and Forge CI disagree about %s", target)
		}
	}
}

func TestHostedSmoke_OperatorSelectedRepoAndReviewedTemplate(t *testing.T) {
	const (
		repository = "another-org/shared-builds"
		path       = "/repos/" + repository
	)

	commit := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name                                              string
		id                                                int64
		pin, tip                                          string
		checkOnly, drift, noReceipt, wantDispatch, wantOK bool
	}{
		{"resolve read-only", 51, "", commit, true, false, false, false, true},
		{"resolve and dispatch", 51, "", commit, false, false, false, true, true},
		{"matching pin", 51, commit, commit, false, false, false, true, true},
		{"wrong pin", 51, strings.Repeat("b", 40), commit, false, false, false, false, false},
		{"malformed tip", 51, "", "trunk", false, false, false, false, false},
		{"replacement repository", 52, "", commit, false, false, false, false, false},
		{"workflow drift", 51, "", commit, false, true, false, false, false},
		{"missing run receipt", 51, "", commit, false, false, true, true, false},
		{"project", 51, commit, commit, false, false, false, true, true},
		{"project workflow drift", 51, commit, commit, false, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := HostedSmokeRequest{Repository: repository, RepositoryID: tc.id, Commit: tc.pin, Target: "darwin/amd64", CheckOnly: tc.checkOnly}
			project := strings.HasPrefix(tc.name, "project")
			workflowPath, file, ref, inputs := hostedSmokePath, hostedworkflow.File, "trunk", 3

			body := hostedworkflow.Smoke()
			if project {
				body = "test reviewed project workflow"
				workflowPath, file, ref, inputs = hostedProjectPath, hostedProjectFile, "build-v1", 4
				request.Tag, request.PlanSHA256 = ref, strings.Repeat("d", 64)
				request.WorkflowSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			}

			posts := 0
			nonce := ""

			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, incoming *http.Request) {
				respond := func(body any) {
					if err := json.NewEncoder(response).Encode(body); err != nil {
						http.Error(response, err.Error(), http.StatusInternalServerError)
					}
				}

				switch incoming.Method + " " + incoming.URL.Path {
				case "GET " + path:
					respond(map[string]any{"id": 51, "full_name": repository, "default_branch": "trunk", "private": project})
				case "GET " + path + "/branches/trunk":
					respond(map[string]any{"commit": map[string]any{"sha": tc.tip}})
				case "GET " + path + "/git/ref/tags/build-v1":
					respond(map[string]any{"ref": "refs/tags/build-v1", "object": map[string]any{"type": "commit", "sha": commit}})
				case "GET " + path + "/git/ref/heads/build-v1":
					response.WriteHeader(http.StatusNotFound)
				case "GET " + path + "/contents/" + workflowPath:
					if incoming.URL.Query().Get("ref") != commit {
						t.Error("workflow was not read at the reviewed commit")
					}

					content := body
					if tc.drift {
						content = "X" + content[1:]
					}

					respond(map[string]any{"type": "file", "path": workflowPath, "size": len(content), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(content))})
				case "GET " + path + "/actions/workflows/" + file:
					respond(map[string]any{"id": 123, "state": "active", "path": workflowPath})
				case "POST " + path + "/actions/workflows/123/dispatches":
					posts++

					var input sdk.CreateWorkflowDispatchEventRequest
					if err := json.NewDecoder(incoming.Body).Decode(&input); err != nil {
						t.Error(err)
					}

					nonce, _ = input.Inputs["request-id"].(string)
					if input.Ref != ref || len(nonce) != 32 || input.ReturnRunDetails == nil || !*input.ReturnRunDetails || len(input.Inputs) != inputs || input.Inputs["expected-commit"] != commit || input.Inputs["target"] != "darwin/amd64" || (project && input.Inputs["plan-sha256"] != request.PlanSHA256) {
						t.Errorf("unexpected dispatch: %+v", input)
					}

					if tc.noReceipt {
						response.WriteHeader(http.StatusNoContent)

						return
					}

					respond(map[string]any{"workflow_run_id": 987})
				default:
					t.Errorf("unexpected HTTP request: %s %s", incoming.Method, incoming.URL.Path)
					response.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()

			api, err := sdk.NewClient(sdk.WithHTTPClient(server.Client()), sdk.WithURLs(new(server.URL+"/"), nil))
			if err != nil {
				t.Fatal(err)
			}

			receipt, err := dispatchHostedSmoke(t.Context(), api, request)

			wantPosts := 0
			if tc.wantDispatch {
				wantPosts = 1
			}

			if (err == nil) != tc.wantOK || posts != wantPosts {
				t.Fatalf("receipt=%+v err=%v posts=%d", receipt, err, posts)
			}

			if tc.wantOK && (receipt.RepositoryID != tc.id || receipt.Commit != commit || receipt.RequestID != nonce || receipt.PlanSHA256 != request.PlanSHA256) {
				t.Fatalf("incorrect receipt: %+v", receipt)
			}

			if tc.wantOK && tc.wantDispatch && receipt.RunID != 987 {
				t.Fatalf("incorrect run ID: %+v", receipt)
			}

			if tc.noReceipt && !strings.Contains(err.Error(), nonce) {
				t.Fatal("uncertain dispatch did not include its request ID")
			}
		})
	}
}

func TestHostedSmokeTag_RequiresExactUnambiguousCommit(t *testing.T) {
	const tag = "forge-ci-smoke-v1"

	commit := strings.Repeat("a", 40)

	for _, scenario := range []string{"exact", "moved tag", "annotated tag", "matching branch", "unknown branch"} {
		t.Run(scenario, func(t *testing.T) {
			const repoPath = "/repos/example-org/lender/git/ref/"

			api, err := sdk.NewClient(sdk.WithTransport(contractTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet {
					t.Fatal("tag admission attempted a write")
				}

				status := http.StatusOK
				body := "{}"

				switch req.URL.Path {
				case repoPath + "tags/" + tag:
					sha, kind := commit, "commit"
					if scenario == "moved tag" {
						sha = strings.Repeat("b", 40)
					}

					if scenario == "annotated tag" {
						kind = "tag"
					}

					body = fmt.Sprintf(`{"ref":"refs/tags/%s","object":{"sha":"%s","type":"%s"}}`, tag, sha, kind)
				case repoPath + "heads/" + tag:
					status = http.StatusNotFound
					if scenario == "matching branch" {
						status = http.StatusOK
					}

					if scenario == "unknown branch" {
						status = http.StatusForbidden
					}
				default:
					t.Fatalf("unexpected tag admission endpoint: %s", req.URL.Path)
				}

				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})))
			if err != nil {
				t.Fatal(err)
			}

			ref, sha, err := resolveHostedSmokeRef(t.Context(), api, HostedSmokeRequest{Tag: tag, Commit: commit}, "example-org", "lender", "main")
			if scenario == "exact" {
				if err != nil || ref != tag || sha != commit {
					t.Fatalf("resolved %q %q: %v", ref, sha, err)
				}
			} else if err == nil || ref != "" || sha != "" {
				t.Fatalf("accepted unverified tag %q %q: %v", ref, sha, err)
			}
		})
	}

	request := HostedSmokeRequest{Repository: "example-org/lender", RepositoryID: 1, Target: "darwin/arm64", Tag: tag}
	if request.Validate() == nil {
		t.Fatal("an unpinned tag was accepted")
	}
}
