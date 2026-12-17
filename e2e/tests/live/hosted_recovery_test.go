// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

func TestGitHubPromotion_PostWriteRecovery(t *testing.T) {
	t.Run(liveCase(t, "github"), hostedPromotionRecovery)
}

func hostedPromotionRecovery(t *testing.T) {
	if os.Getenv("FORGE_CI_E2E_GHCR_SCRATCH") != "1" {
		t.Skip("requires disposable GHCR publication")
	}
	d := openGitHubDriver(t)
	runHostedRecovery(t, d, transferWorkflow(t, recoveryTemplate(t, "recovery.yml")))
}

func recoveryTemplate(t *testing.T, name string) string {
	t.Helper()

	return string(readFixtureBytes(t, filepath.Join(fixturePath(t, "github-recovery"), name+".tmpl")))
}

func runHostedRecovery(t *testing.T, d *live.GitHubDriver, workflow string) []*github.WorkflowRun {
	t.Helper()
	ctx := workContext(t)
	files := map[string]string{
		".github/workflows/seed.yml":     recoveryTemplate(t, "seed.yml"),
		".github/workflows/recovery.yml": workflow,
	}
	repo := live.NewScratchRepo(ctx, t, d, "recovery", live.RepoOpts{Private: true})
	pkg := d.GuardPrivatePackage(ctx, t, repo, requiredEnv(t, "GHCR_CONTROLLER_FILE"), false)
	trigger := live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "seed.yml", Overlays: files}
	head, err := d.PushTree(ctx, repo, t.TempDir(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	seed := lifecycleRun(t, d, repo, head, trigger)
	id, err := pkg.Confirm(ctx)
	if err != nil {
		t.Fatal(err)
	}
	images := recoverySeed(t, pkg, "ghcr.io/"+repo.Owner+"/"+repo.Name)
	key, password := disposableCosignKey(t)
	public := string(readFixtureBytes(t, requiredEnv(t, "COSIGN_PUBLIC_KEY_FILE")))
	if err = d.ConfigureRecovery(ctx, seed, key, password, public, string(images.files["dist/release-images.json"]), images.digest); err != nil {
		t.Fatal(err)
	}

	first, err := d.DispatchRecovery(ctx, seed, "promote", "")
	if err != nil {
		t.Fatal(err)
	}
	checkRecoveryJobs(t, first, "promote", "prepare", "sign")
	requireRecoveryStep(t, first.Jobs["promote"], "Recover original journal", "skipped")
	requireRecoveryStep(t, first.Jobs["promote"], "Promote QA", "failure")
	requireRecoveryStep(t, first.Jobs["promote"], "Retain journal", "success")
	original := images.receipts(t, d, first, "1")
	images.check(t, pkg, true)
	t.Logf("repository=%d package=%d source=%s run=%s failed-job=%d checkpoint=%s journal=%d", repo.ID, id, head, first.Run.ID, first.Jobs["promote"].GetID(), images.digest, first.Artifacts["recovery-1"].GetID())

	retry, err := d.RetryRecovery(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	checkRecoveryRetry(t, first, retry)
	if !bytes.Equal(original, images.receipts(t, d, retry, "1")) || !bytes.Equal(original, images.receipts(t, d, retry, "2")) {
		t.Fatal("retry replaced the original pre-write journal")
	}
	images.check(t, pkg, true)
	rolled, err := d.DispatchRecovery(ctx, seed, "rollback", first.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkRecoveryJobs(t, rolled, "", "rollback")
	if len(rolled.Artifacts) != 0 {
		t.Fatal("rollback produced unexpected artifacts")
	}
	requireRecoveryStep(t, rolled.Jobs["rollback"], "Recover original journal", "success")
	requireRecoveryStep(t, rolled.Jobs["rollback"], "Restore QA", "success")
	images.check(t, pkg, false)

	refused, err := d.DispatchRecovery(ctx, seed, "mismatch", "")
	if err != nil {
		t.Fatal(err)
	}
	checkRecoveryJobs(t, refused, "sign", "prepare")
	if len(refused.Artifacts) != 1 {
		t.Fatal("expected only the unmodified checkpoint on refusal")
	}
	images.checkCheckpoint(t, d, refused)
	requireRecoveryStep(t, refused.Jobs["sign"], "Change second attachment", "success")
	requireRecoveryStep(t, refused.Jobs["sign"], "Validate exact checkpoint", "failure")
	requireRecoveryStep(t, refused.Jobs["sign"], "Confirm digest refusal", "success")
	requireRecoveryStep(t, refused.Jobs["sign"], "Sign admitted images", "skipped")
	images.check(t, pkg, false)
	runs, tags, releases, err := d.GitHubLifecycleInventory(ctx, repo)
	want := map[string]int{seed.ID: 1, first.Run.ID: 2, rolled.Run.ID: 1, refused.Run.ID: 1}
	if err != nil || len(want) != 4 || len(runs) != 4 || len(tags) != 0 || len(releases) != 0 {
		t.Fatalf("unexpected recovery history or product publication: %v", err)
	}
	for _, run := range runs {
		key := strconv.FormatInt(run.GetID(), 10)
		if run.GetHeadSHA() != head || want[key] != run.GetRunAttempt() || run.GetRunAttempt() < 1 {
			t.Fatal("unexpected recovery attempt")
		}
		delete(want, key)
	}
	t.Logf("retried-job=%d rollback=%s refused=%s", retry.Jobs["promote"].GetID(), rolled.Run.ID, refused.Run.ID)

	return runs
}

func requireRecoveryStep(t *testing.T, job *github.WorkflowJob, name, conclusion string) {
	t.Helper()
	found := false
	for _, step := range job.Steps {
		if step.GetName() != name {
			continue
		}
		if found || step.GetStatus() != "completed" || step.GetConclusion() != conclusion {
			t.Fatalf("unexpected %s in job %d", name, job.GetID())
		}
		found = true
	}
	if !found {
		t.Fatalf("job %d missing %s", job.GetID(), name)
	}
}

func checkRecoveryJobs(t *testing.T, a live.RecoveryAttempt, failed string, passed ...string) {
	t.Helper()
	want := map[string]string{"prepare": "skipped", "sign": "skipped", "promote": "skipped", "publish": "skipped", "rollback": "skipped"}
	conclusion := "success"
	for _, name := range passed {
		want[name] = "success"
	}
	if failed != "" {
		conclusion, want[failed] = "failure", "failure"
	}
	if a.Run.Conclusion != conclusion || len(a.Jobs) != len(want) {
		t.Fatalf("run %s ended %s with %d jobs", a.Run.ID, a.Run.Conclusion, len(a.Jobs))
	}
	for name, status := range want {
		job := a.Jobs[name]
		if job.GetConclusion() != status {
			t.Fatalf("run %s %s: got %s want %s", a.Run.ID, name, job.GetConclusion(), status)
		}
		// GitHub projects successful dependencies into the rerun. They
		// reject execution outside attempt one; projected steps and
		// runner metadata are not fresh execution evidence.
		if status == "skipped" || name == "publish" || job.GetRunAttempt() == 2 && (name == "prepare" || name == "sign") {
			continue
		}
		requireRecoveryStep(t, job, "Verify pinned CLI", "success")
		if name == "prepare" {
			requireRecoveryStep(t, job, "Seal checkpoint", "success")
		}
		if name == "promote" || name == "rollback" {
			requireRecoveryStep(t, job, "Validate exact checkpoint", "success")
			requireRecoveryStep(t, job, "Verify both signed subjects", "success")
		}
		if name == "sign" && status == "success" {
			requireRecoveryStep(t, job, "Validate exact checkpoint", "success")
			requireRecoveryStep(t, job, "Sign admitted images", "success")
		}
	}
}

func checkRecoveryRetry(t *testing.T, first, retry live.RecoveryAttempt) {
	t.Helper()
	if len(retry.Original) != len(first.Jobs) {
		t.Fatal("retry changed original job inventory")
	}
	for name, original := range first.Jobs {
		old := retry.Original[name]
		if old.GetID() != original.GetID() || old.GetConclusion() != original.GetConclusion() {
			t.Fatalf("retry lost original %s", name)
		}
	}
	checkRecoveryJobs(t, retry, "", "prepare", "sign", "promote", "publish")
	requireRecoveryStep(t, retry.Jobs["promote"], "Recover original journal", "success")
	requireRecoveryStep(t, retry.Jobs["promote"], "Promote QA", "success")
	requireRecoveryStep(t, retry.Jobs["promote"], "Retain journal", "success")
	requireRecoveryStep(t, retry.Jobs["publish"], "Witness successful retry", "success")
	for name, item := range first.Artifacts {
		got := retry.Artifacts[name]
		if got.GetID() != item.GetID() || got.GetDigest() != item.GetDigest() {
			t.Fatalf("replaced %s archive", name)
		}
	}
	if len(first.Artifacts) != 2 || len(retry.Artifacts) != 3 {
		t.Fatal("expected only the checkpoint and one journal per attempt")
	}
}

type recoveryImages struct {
	image, digest string
	old, next     map[string]string
	files         map[string][]byte
	evidence      map[string][]string
	tags          []string
}

func recoveryTag(t *testing.T, pkg *live.ScratchPackage, tag string) string {
	t.Helper()
	raw, err := pkg.Manifest(workContext(t), tag)
	if err != nil {
		t.Fatalf("read GHCR %s: %v", tag, err)
	}

	return "sha256:" + reviewHash(raw)
}

func recoverySeed(t *testing.T, pkg *live.ScratchPackage, image string) recoveryImages {
	t.Helper()
	r := recoveryImages{image: image, old: map[string]string{}, next: map[string]string{}, files: map[string][]byte{}, evidence: map[string][]string{}}
	unique := map[string]bool{}
	tags, err := pkg.Tags(workContext(t))
	slices.Sort(tags)
	if err != nil || !slices.Equal(tags, []string{"stage-qa-a", "stage-qa-b", "staging-v0.0.2-a", "staging-v0.0.2-b", "v0.0.1-a", "v0.0.1-b"}) {
		t.Fatalf("unexpected seed inventory before promotion: %v (%v)", tags, err)
	}
	ledger := make([]map[string]string, 0, 2)
	for _, role := range []string{"a", "b"} {
		old, next := recoveryTag(t, pkg, "v0.0.1-"+role), recoveryTag(t, pkg, "staging-v0.0.2-"+role)
		if recoveryTag(t, pkg, "stage-qa-"+role) != old {
			t.Fatal("QA does not point at original generation")
		}
		r.old[role], r.next[role] = old, next
		unique[old], unique[next] = true, true
		ledger = append(ledger, map[string]string{"role": role, "image_kind": "release", "digest": next, "ref": image + "@" + next,
			"candidate_tag": image + ":staging-v0.0.2-" + role, "final_tag": image + ":v0.0.2-" + role})
		r.files["dist/provenance-"+role+".json"] = []byte(fmt.Sprintf(`{"fixture":"primitive-recovery","image":"%s"}`, role))
	}
	if len(unique) != 4 {
		t.Fatal("expected four distinct fixture manifests")
	}
	raw, err := json.Marshal(ledger)
	if err != nil {
		t.Fatal(err)
	}
	r.files["dist/release-images.json"] = raw
	var sums strings.Builder
	for _, path := range slices.Sorted(maps.Keys(r.files)) {
		fmt.Fprintf(&sums, "%s  ./%s\n", reviewHash(r.files[path]), path)
	}
	r.digest = reviewHash([]byte(sums.String()))

	return r
}

func (r *recoveryImages) check(t *testing.T, pkg *live.ScratchPackage, promoted bool) {
	t.Helper()
	if _, err := pkg.Confirm(workContext(t)); err != nil {
		t.Fatal(err)
	}
	tags, err := pkg.Tags(workContext(t))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(tags)
	if r.tags != nil && !slices.Equal(tags, r.tags) {
		t.Fatalf("tag inventory changed after promotion: got %v want %v", tags, r.tags)
	}
	r.tags = tags
	stage := r.old
	if promoted {
		stage = r.next
	}
	for role, next := range r.next {
		for tag, want := range map[string]string{"v0.0.1-" + role: r.old[role], "staging-v0.0.2-" + role: next, "v0.0.2-" + role: next, "stage-qa-" + role: stage[role]} {
			if got := recoveryTag(t, pkg, tag); got != want {
				t.Fatalf("%s got %s want %s", tag, got, want)
			}
		}
		got, err := pkg.Evidence(workContext(t), next)
		if err != nil || r.evidence[role] != nil && !slices.Equal(got, r.evidence[role]) {
			t.Fatalf("missing or changed evidence for %s: %v", role, err)
		}
		r.evidence[role] = got
	}
}

func recoveryArchive(t *testing.T, d *live.GitHubDriver, a live.RecoveryAttempt, name string, want map[string]int64) map[string][]byte {
	t.Helper()
	if a.Artifacts[name] == nil {
		t.Fatalf("missing %s", name)
	}
	body, err := d.GitHubPrivateArtifact(workContext(t), a.Run, a.Artifacts[name])
	if err != nil {
		t.Fatal(err)
	}
	files, err := live.ReadArtifactZip(body, "", want, 1<<20)
	if err != nil {
		t.Fatal(err)
	}

	return files
}

func (r recoveryImages) checkCheckpoint(t *testing.T, d *live.GitHubDriver, a live.RecoveryAttempt) {
	t.Helper()
	files := recoveryArchive(t, d, a, "checkpoint", map[string]int64{"dist/release-images.json": 16384, "dist/provenance-a.json": 1024, "dist/provenance-b.json": 1024})
	if !maps.EqualFunc(files, r.files, bytes.Equal) {
		t.Fatal("checkpoint differs from admitted inputs")
	}
}

func (r recoveryImages) receipts(t *testing.T, d *live.GitHubDriver, a live.RecoveryAttempt, attempt string) []byte {
	t.Helper()
	r.checkCheckpoint(t, d, a)
	const journal = "image-promotions-qa.jsonl"
	state := recoveryArchive(t, d, a, "recovery-"+attempt, map[string]int64{journal: 16384, "post-write.json": 4096})
	var receipt struct {
		Run     string `json:"run"`
		Attempt string `json:"attempt"`
		Source  string `json:"source"`
		Command string `json:"command"`
	}
	if json.Unmarshal(state["post-write.json"], &receipt) != nil || receipt.Run != a.Run.ID || receipt.Attempt != attempt ||
		receipt.Source != a.Run.HeadSHA || receipt.Command != "promotion-returned-success" {
		t.Fatal("missing or foreign post-write receipt")
	}
	if !r.validJournal(state[journal]) {
		t.Fatal("QA journal differs from original registry state")
	}

	return state[journal]
}

func (r recoveryImages) validJournal(data []byte) bool {
	roles := []string{"a", "b"}
	for line := range strings.Lines(string(data)) {
		var record struct {
			Version   int    `json:"version"`
			Stage     string `json:"stage"`
			Source    string `json:"source_ref"`
			Candidate string `json:"candidate_tag"`
			Final     string `json:"final_tag"`
			Existed   *bool  `json:"final_existed"`
			Moving    []struct {
				Tag      string `json:"tag"`
				Previous string `json:"previous_digest"`
			} `json:"moving_tags"`
		}
		if json.Unmarshal([]byte(line), &record) != nil || record.Version != 2 || record.Stage != "qa" || record.Final != "" ||
			record.Existed == nil || *record.Existed || len(record.Moving) != 1 {
			return false
		}
		move := record.Moving[0]
		role, ok := strings.CutPrefix(move.Tag, r.image+":stage-qa-")
		candidate := r.image + ":staging-v0.0.2-" + role
		if !ok || len(roles) == 0 || role != roles[0] || r.old[role] == "" || r.old[role] != move.Previous ||
			record.Candidate != candidate || record.Source != candidate+"@"+r.next[role] {
			return false
		}
		roles = roles[1:]
	}

	return len(roles) == 0
}

func TestOfflineHostedRecoveryJournal(t *testing.T) {
	r := recoveryImages{image: "ghcr.io/org/repo", old: map[string]string{"a": "old-a", "b": "old-b"}, next: map[string]string{"a": "new-a", "b": "new-b"}}
	line := func(role string) string {
		return strings.ReplaceAll(`{"version":2,"stage":"qa","source_ref":"ghcr.io/org/repo:staging-v0.0.2-ROLE@new-ROLE","candidate_tag":"ghcr.io/org/repo:staging-v0.0.2-ROLE","final_existed":false,"moving_tags":[{"tag":"ghcr.io/org/repo:stage-qa-ROLE","previous_digest":"old-ROLE"}]}`+"\n", "ROLE", role)
	}
	valid := line("a") + line("b")
	if !r.validJournal([]byte(valid)) {
		t.Fatal("original QA journal rejected")
	}
	for _, bad := range []string{
		line("a"), line("a") + line("a"), line("b") + line("a"),
		strings.Replace(valid, "old-b", "new-b", 1),
		strings.Replace(valid, "new-a", "new-b", 1),
		strings.Replace(valid, "stage-qa-a", "stage-prod-a", 1),
	} {
		if r.validJournal([]byte(bad)) {
			t.Fatal("accepted incomplete or misbound journal")
		}
	}
}
