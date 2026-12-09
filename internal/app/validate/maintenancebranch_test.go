// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package validate_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	adaptergit "github.com/diggsweden/forge-ci/internal/adapters/git"
	appvalidate "github.com/diggsweden/forge-ci/internal/app/validate"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/isolatedgit"
)

func TestTagCommit_MaintenanceBranchRequiresHeadAndIsolatesHistory(t *testing.T) {
	t.Parallel()

	ig := isolatedgit.NewRepo(t)
	ig.AddBareRemote()

	// Base release v1.0.0 on main.
	ig.AddTag("v1.0.0", "release v1.0.0")
	ig.Git("push", "origin", "main", "refs/tags/v1.0.0")

	// Advance main with v2.x work that must never leak into release/1.x.
	ig.AddFile("v2.txt", "breaking v2 change\n", "feat: v2 breaking change")
	ig.Git("push", "origin", "main")

	// Cut maintenance branch release/1.x from v1.0.0 with a backported patch.
	ig.Git("checkout", "-b", "release/1.x", "v1.0.0")
	ig.AddTag("release-request/v1.0.0-stale", "stale request before backport")
	ig.AddFile("patch.txt", "backport fix\n", "fix(1.x): backport patch")
	ig.Git("push", "origin", "release/1.x")
	ig.AddTag("release-request/v1.0.1", "request patch v1.0.1")

	gitr := &adaptergit.Repo{Dir: ig.Dir}

	// 1. Tag at HEAD of release/1.x passes with --require-head --branch release/1.x.
	var out bytes.Buffer
	if err := appvalidate.TagCommit(context.Background(), gitr, &out, appvalidate.TagCommitInput{
		Tag:         "release-request/v1.0.1",
		Branch:      "release/1.x",
		RequireHead: true,
	}); err != nil {
		t.Fatalf("expected maintenance branch HEAD tag to pass, got: %v", err)
	}

	// 2. The same tag is refused when validated against main (diverged).
	err := appvalidate.TagCommit(context.Background(), gitr, &bytes.Buffer{}, appvalidate.TagCommitInput{
		Tag:         "release-request/v1.0.1",
		Branch:      "main",
		RequireHead: true,
	})
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("validating release/1.x tag against main: err = %v, want ErrValidation", err)
	}

	// 3. A tag behind HEAD of release/1.x is refused under --require-head.
	err = appvalidate.TagCommit(context.Background(), gitr, &bytes.Buffer{}, appvalidate.TagCommitInput{
		Tag:         "release-request/v1.0.0-stale",
		Branch:      "release/1.x",
		RequireHead: true,
	})
	if !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("validating behind-HEAD maintenance tag: err = %v, want ErrValidation", err)
	}

	// 4. Commit range v1.0.0..release-request/v1.0.1 carries only release/1.x work.
	subjects := strings.TrimSpace(ig.Git("log", "--format=%s", "v1.0.0..release-request/v1.0.1"))
	if subjects != "fix(1.x): backport patch" {
		t.Errorf("maintenance branch changelog subjects = %q, want only backport patch", subjects)
	}
}
