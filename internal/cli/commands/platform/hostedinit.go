// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package platform

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/urfave/cli/v3"

	hostedworkflow "github.com/diggsweden/forge-ci/examples/hosted-build/github-actions"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

const hostedWorkflowDir = ".github/workflows"

func hostedInitCmd() *cli.Command {
	return &cli.Command{
		Name:  "hosted-init",
		Usage: "preview or install the fixed GitHub-hosted smoke workflow in a local lender checkout",
		Description: "Without --repo-root, print the reviewed workflow. With --repo-root, install it in that local Git checkout. " +
			"This never contacts GitHub, commits changes, reads credentials or starts a job. Review and publish the workflow to the lender's default branch before dispatching it.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "repo-root", Usage: "root of an existing local Git checkout, including an empty clone"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("hosted-init takes no positional arguments: %w", errs.ErrUsage)
			}

			if err := ctx.Err(); err != nil {
				return err
			}

			if !cmd.IsSet("repo-root") {
				_, err := io.WriteString(cmd.Root().Writer, hostedworkflow.Smoke())

				return err
			}

			if err := installHostedWorkflow(cmd.String("repo-root")); err != nil {
				return err
			}

			_, err := fmt.Fprintf(cmd.Root().Writer, "Ready: %s/%s\nReview the file and publish it to the lender's default branch. No GitHub changes were made.\n", hostedWorkflowDir, hostedworkflow.File)

			return err
		},
	}
}

func installHostedWorkflow(repo string) error {
	if repo == "" {
		return fmt.Errorf("--repo-root must name the checkout root: %w", errs.ErrUsage)
	}

	root, err := os.OpenRoot(repo)
	if err != nil {
		return fmt.Errorf("open lender checkout: %w", err)
	}

	defer func() { _ = root.Close() }()

	marker, err := root.Lstat(".git")
	if err != nil || (!marker.IsDir() && !marker.Mode().IsRegular()) {
		return fmt.Errorf("--repo-root must be a Git checkout root; clone or initialize the lender repo first: %w", errs.ErrUsage)
	}

	for _, dir := range []string{".github", hostedWorkflowDir} {
		if err := root.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", dir, err)
		}

		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("%s is not a real directory in the checkout: %w", dir, errs.ErrValidation)
		}
	}

	return installSmokeFile(root)
}

func installSmokeFile(root *os.Root) error {
	workflow := filepath.Join(hostedWorkflowDir, hostedworkflow.File)

	temp := filepath.Join(hostedWorkflowDir, ".forge-ci-hosted-init-"+rand.Text())

	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("stage hosted workflow: %w", err)
	}
	defer func() { _ = root.Remove(temp) }()

	_, writeErr := io.WriteString(file, hostedworkflow.Smoke())
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write hosted workflow: %w", err)
	}
	// Link publishes the complete file without following or replacing an
	// existing destination, including when installers run concurrently.
	if err := root.Link(temp, workflow); errors.Is(err, fs.ErrExist) {
		if info, statErr := root.Lstat(workflow); statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(hostedworkflow.Smoke())) {
			if current, readErr := root.ReadFile(workflow); readErr == nil && string(current) == hostedworkflow.Smoke() {
				return nil
			}
		}

		return fmt.Errorf("%s already exists and differs; no overwrite: %w", workflow, errs.ErrValidation)
	} else if err != nil {
		return fmt.Errorf("install hosted workflow: %w", err)
	}

	return nil
}
