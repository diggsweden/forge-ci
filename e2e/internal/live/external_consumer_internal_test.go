// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import "testing"

func requireConsumerSignOff(t *testing.T, c ExternalConsumer, commit string) {
	t.Helper()
	const identity = "forge-ci-e2e <forge-ci-e2e@example.invalid>"
	const want = identity + "\nSigned-off-by: " + identity + "\n"
	if got := c.git(t, "show", "-s", "--format=%an <%ae>%n%(trailers)", commit); got != want {
		t.Fatalf("author and trailers of %s: got %q, want %q", commit, got, want)
	}
}

func TestExternalConsumer_CommentSource(t *testing.T) {
	input := ExternalConsumer{dir: t.TempDir()}
	input.git(t, "init", "--initial-branch=main")
	input.put(t, "README.md", "100644", "Reviewed input\n")
	input.git(t, "checkout-index", "--all")
	input.git(t, "commit", "-m", "consumer")
	head := input.git(t, "rev-parse", "HEAD")
	tree := input.git(t, "rev-parse", "HEAD^{tree}")
	source := FreezeConsumer(t, input.dir, head)
	staged := source.StageCommentSource(t, PublishedLayer{})
	requireConsumerSignOff(t, staged, staged.Main)
	requireConsumerSignOff(t, staged, staged.Head)
	if staged.git(t, "rev-parse", staged.Main+"^{tree}") != tree {
		t.Fatal("comment staging changed the reviewed tree")
	}
	const marker = ".forge-ci-consumer-trial"
	if staged.git(t, "diff", "--name-status", staged.Main, staged.Head) != "A\t"+marker {
		t.Fatal("expected only a new trial marker")
	}
	body := "# SPDX-FileCopyrightText" + ": 2026 Digg - Agency for Digital Government\n#\n" +
		"# SPDX-License-Identifier" + ": CC0-1.0\n\n" + head + "\n"
	want := consumerGit(t, staged.dir, body, "hash-object", "--stdin")
	if got := staged.git(t, "rev-parse", staged.Head+":"+marker); got != want {
		t.Fatalf("marker blob %s, want %s", got, want)
	}
	requireConsumerHEAD(t, input.dir, head)
}
