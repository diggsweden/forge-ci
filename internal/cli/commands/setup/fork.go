// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package setup

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/git"
	"github.com/diggsweden/forge-ci/internal/app/releasesetup"
	"github.com/diggsweden/forge-ci/internal/cli/dryrun"
	domain "github.com/diggsweden/forge-ci/internal/domain/consumer"
)

func forkCmd() *cli.Command {
	return &cli.Command{
		Name:  "fork",
		Usage: "generate a Forgejo or GitLab softfork overlay (.forge-ci/consumer-defaults.yml and self-* workflows)",
		Description: `Renders a clean softfork overlay inside a local forge-ci checkout without
editing upstream Go sources. For Forgejo, renders .forge-ci/consumer-defaults.yml
plus self-signer-image.yml, self-release.yml, self-runtime-images.yml (and
optionally self-kaniko-job-image.yml) from examples/forgejo/. For GitLab,
renders .forge-ci/consumer-defaults.yml and prints the mirror/signer checklist.

Existing files are never overwritten unless --force is passed.

EXAMPLES:
   # Preview a Forgejo fork overlay on codefloe.com:
   forge-ci setup fork --forge forgejo --host codefloe.com --owner myorg \
     --signer-image-repo ghcr.io/myorg/forge-ci-signer \
     --kaniko-image-repo ghcr.io/myorg/forge-ci-kaniko-job --dry-run

   # Write a GitLab fork's consumer-defaults.yml:
   forge-ci setup fork --forge gitlab --host gitlab.example.org --owner platform/ci`,
		Flags: []cli.Flag{
			rootFlag(),
			&cli.StringFlag{Name: "forge", Required: true, Usage: "target forge: forgejo or gitlab"},
			&cli.StringFlag{Name: "host", Required: true, Usage: "bare forge hostname without scheme (e.g. codefloe.com, gitlab.example.org)"},
			&cli.StringFlag{Name: "owner", Required: true, Usage: "organization or GitLab group path hosting this fork (e.g. myorg or platform/ci)"},
			&cli.StringFlag{Name: "commit", Usage: "commit SHA to pin in Forgejo self-* workflows (default: HEAD of --root)"},
			&cli.StringFlag{Name: "policy-word", Usage: "fork:<word> release-policy namespace (default: last path segment of --owner)"},
			&cli.StringFlag{Name: "signer-image-repo", Usage: "OCI repository for the fork's signer image (default: <host>/<owner>/forge-ci-signer)"},
			&cli.StringFlag{Name: "kaniko-image-repo", Usage: "optional OCI repository for the kaniko job image (on Forgejo, also renders self-kaniko-job-image.yml)"},
			&cli.StringFlag{Name: "signer-image", Usage: "optional digest-pinned signer image once built (@sha256:...)"},
			&cli.StringFlag{Name: "go-build-image", Usage: "optional digest-pinned golang build image for Forgejo self-runtime-images.yml (@sha256:...)"},
			&cli.StringFlag{Name: "check-image", Usage: "optional digest-pinned GitLab check job image (@sha256:...)"},
			&cli.StringFlag{Name: "cosign-public-key-sha256", Usage: "optional 64-hex SHA-256 of the fork's cosign public key"},
			&cli.BoolFlag{Name: "force", Usage: "overwrite existing overlay files (useful when refreshing from upstream)"},
			dryrun.Flag("overlay file writes (lists the files that would be written and next steps)"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			root := cmd.String("root")
			isForgejo := strings.EqualFold(strings.TrimSpace(cmd.String("forge")), "forgejo")

			var (
				headCommit string
				headErr    error
			)

			if isForgejo {
				head, err := (&git.Repo{Dir: root}).RevParse(ctx, "HEAD")
				if err != nil {
					headErr = err
				} else {
					headCommit = strings.ToLower(strings.TrimSpace(head))
				}
			}

			commit := strings.ToLower(strings.TrimSpace(cmd.String("commit")))
			if commit == "" && isForgejo {
				if headErr != nil {
					return fmt.Errorf("setup fork: resolve HEAD (pass --commit explicitly if not in a Git checkout): %w", headErr)
				}

				commit = headCommit
			}

			res, err := releasesetup.SetupFork(releasesetup.ForkSetupInput{
				Root: root,
				Fork: domain.ForkInput{
					Forge:                 cmd.String("forge"),
					Host:                  cmd.String("host"),
					Owner:                 cmd.String("owner"),
					Commit:                commit,
					PolicyWord:            cmd.String("policy-word"),
					SignerImageRepository: cmd.String("signer-image-repo"),
					KanikoImageRepository: cmd.String("kaniko-image-repo"),
					SignerImage:           cmd.String("signer-image"),
					GoBuildImage:          cmd.String("go-build-image"),
					CheckImage:            cmd.String("check-image"),
					CosignPublicKeySHA256: cmd.String("cosign-public-key-sha256"),
				},
				DryRun: dryrun.Enabled(cmd),
				Force:  cmd.Bool("force"),
			})

			out := writer(cmd)
			if len(res.Conflicts) > 0 {
				_, _ = fmt.Fprintln(out, "Existing overlay files (pass --force to refresh):")
				for _, path := range res.Conflicts {
					_, _ = fmt.Fprintf(out, "  %s\n", path)
				}
			}

			if err != nil {
				return err
			}

			printForkResult(out, res, isForgejo, headCommit, commit)

			return nil
		},
	}
}

func printForkResult(out io.Writer, res releasesetup.ForkSetupResult, isForgejo bool, headCommit, commit string) {
	if isForgejo && headCommit != "" && commit != "" && commit != headCommit {
		_, _ = fmt.Fprintf(out, "Warning: --commit %s differs from HEAD (%s); templates are rendered from HEAD — verify action inputs match the pinned commit.\n",
			shortSHA(commit), shortSHA(headCommit))
	}

	verb := "Wrote"
	if res.DryRun {
		verb = "[dry-run] Would write"
	}

	_, _ = fmt.Fprintf(out, "%s %d fork overlay file(s):\n", verb, len(res.Written))
	for _, path := range res.Written {
		_, _ = fmt.Fprintf(out, "  %s\n", path)
	}

	if len(res.Placeholders) > 0 {
		_, _ = fmt.Fprintln(out, "\nRemaining placeholders to fill before running:")
		for _, item := range res.Placeholders {
			_, _ = fmt.Fprintf(out, "  %s\n", item)
		}
	}

	_, _ = fmt.Fprintln(out, "\nNext steps:")
	for _, step := range res.Steps {
		_, _ = fmt.Fprintf(out, "  %s\n", step)
	}
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}

	return sha
}
