// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package live provides the minimal, zero-internal-import black-box E2E
// harness for Forge CI built directly on codefloe.com/itiquette/forge-lab-contract.
package live

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/githubcontext"
	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

const (
	// DefaultAccount is the forge-lab account allocated for Forge CI E2E runs.
	DefaultAccount = "forgeci"
	// DefaultNamespace is the scratch-repository prefix enforced by labclient.
	DefaultNamespace = "fci-"
)

// Config locates the Forge Lab targets and the checkout to publish.
type Config struct {
	Account         string
	Namespace       string
	ContractFile    string
	Endpoints       []labcontract.EndpointName
	EngineSourceDir string
}

// ConfigFromEnv loads Config from the standard environment variables without
// touching the filesystem or network.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		Account:         DefaultAccount,
		Namespace:       DefaultNamespace,
		ContractFile:    strings.TrimSpace(os.Getenv(labcontract.ContractFileEnv)),
		EngineSourceDir: strings.TrimSpace(os.Getenv("FORGE_CI_TEST_SOURCE")),
	}

	if raw := strings.TrimSpace(os.Getenv(labcontract.EndpointsEnv)); raw != "" {
		endpoints, err := labcontract.ParseEndpointNames(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", labcontract.EndpointsEnv, err)
		}

		cfg.Endpoints = endpoints
	}

	return cfg, nil
}

// OpenLabSession opens a locked, CA-trusting forge-lab-contract session for
// Forgejo and/or GitLab endpoints.
func OpenLabSession(cfg Config) (*labclient.Session, error) {
	account := cfg.Account
	if account == "" {
		account = DefaultAccount
	}

	namespace := cfg.Namespace
	if namespace == "" {
		namespace = DefaultNamespace
	}

	return labclient.OpenSession(labclient.SessionOptions{
		Account:      account,
		ContractFile: cfg.ContractFile,
		Namespace:    namespace,
		Endpoints:    cfg.Endpoints,
	})
}

// ExplainContract loads the lab contract read-only (no lock, no writes) and
// returns a human-readable summary of endpoints, credentials, and runners.
func ExplainContract(cfg Config) (string, string, error) {
	account := cfg.Account
	if account == "" {
		account = DefaultAccount
	}

	var (
		contract *labcontract.Contract
		path     string
		err      error
	)

	if cfg.ContractFile != "" {
		path = cfg.ContractFile
		contract, err = labcontract.LoadAccount(account, path)
	} else {
		contract, path, err = labcontract.LocateAndLoad(account)
	}

	if err != nil {
		return "", "", err
	}

	return labcontract.Explain(contract, time.Now()), path, nil
}

// LoadGitHubContext loads the hosted GitHub session context (v4).
func LoadGitHubContext(path string) (*githubcontext.Context, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("github context path is empty: %w", ErrMissingInput)
	}

	return githubcontext.Load(path)
}

// ResolveEngineRef selects the published layer for the hosted GitHub PR.
func ResolveEngineRef(ctx context.Context) (string, error) {
	if ref := strings.TrimSpace(os.Getenv("FORGE_CI_E2E_ENGINE_REF")); ref != "" {
		return ref, nil
	}

	if source := strings.TrimSpace(os.Getenv("FORGE_CI_TEST_SOURCE")); source != "" {
		cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
		cmd.Dir = source
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("resolve HEAD in FORGE_CI_TEST_SOURCE (%s): %w", source, err)
		}

		sha := strings.TrimSpace(string(out))
		if sha != "" {
			return sha, nil
		}
	}

	return defaultBranch, nil
}
