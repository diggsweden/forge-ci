// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package livetest

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-github/v91/github"

	githubadapter "github.com/diggsweden/forge-ci/internal/adapters/github"
)

func TestHostedSmokeRun_RequiresDispatchedRepositoryAndWorkflow(t *testing.T) {
	receipt := githubadapter.HostedSmokeReceipt{
		RepositoryID: 11, WorkflowID: 22, RunID: 33,
		Commit: strings.Repeat("a", 40), RequestID: strings.Repeat("b", 32),
	}

	run := &github.WorkflowRun{
		ID: new(receipt.RunID), RunAttempt: new(1), Event: new("workflow_dispatch"),
		HeadSHA: new(receipt.Commit), WorkflowID: new(receipt.WorkflowID),
		Path: new(".github/workflows/" + hostedSmokeWorkflow), DisplayTitle: new("Forge CI hosted smoke " + receipt.RequestID),
		Repository: &github.Repository{ID: new(receipt.RepositoryID)},
	}
	if !matchesHostedSmokeRun(run, receipt) {
		t.Fatal("the dispatched run did not match")
	}

	wrongRepo, wrongWorkflow := receipt, receipt
	wrongRepo.RepositoryID++

	wrongWorkflow.WorkflowID++
	if matchesHostedSmokeRun(run, wrongRepo) || matchesHostedSmokeRun(run, wrongWorkflow) {
		t.Fatal("matched a run from a different repository or workflow")
	}
}

func TestHostedSmokeDownload_RequiresApprovedHTTPSOrigin(t *testing.T) {
	for _, tc := range []struct {
		location string
		want     bool
	}{
		{"https://host.blob.core.windows.net/archive?sig=example", true},
		{"https://results.actions.githubusercontent.com/archive", true},
		{"http://host.blob.core.windows.net/archive", false},
		{"https://host.blob.core.windows.net:444/archive", false},
		{"https://name@host.blob.core.windows.net/archive", false},
		{"https://host.blob.core.windows.net.example.org/archive", false},
		{"https://forgelab.internal/archive", false},
		{"/archive", false},
	} {
		location, err := url.Parse(tc.location)
		if err != nil || allowedHostedSmokeBlob(location) != tc.want {
			t.Fatalf("location %q: allowed=%v, error=%v", tc.location, allowedHostedSmokeBlob(location), err)
		}
	}
}

func TestHostedSmokeJob_RequiresRequestedRunnerLabel(t *testing.T) {
	job := &github.WorkflowJob{ID: new(int64(11)), RunID: new(int64(22)), RunAttempt: new(int64(1)), Name: new(hostedSmokeJob),
		Status: new("completed"), Conclusion: new("success"), Labels: []string{"macos-15-intel"}}
	if !matchesHostedSmokeJob(job, 22, "macos-15-intel") || matchesHostedSmokeJob(job, 22, "macos-15") {
		t.Fatal("runner label check did not distinguish Intel and Apple Silicon")
	}
}

func TestHostedSmokeArchive_VerifiesNativeTargetAndExactEvidence(t *testing.T) {
	const runID = 33

	commit, request := strings.Repeat("a", 40), strings.Repeat("b", 32)

	for _, target := range []string{"darwin/arm64", "darwin/amd64", "linux/amd64"} {
		t.Run(target, func(t *testing.T) {
			platform, ok := nativeHostedTarget(target)
			if !ok {
				t.Fatal("target not admitted")
			}

			version := "15.7.1"

			wrong := nativeSmokeHeader(t, hostedTarget{cpu: macho.CpuArm64, kernel: "Darwin"})
			if platform.cpu == macho.CpuArm64 {
				wrong = nativeSmokeHeader(t, hostedTarget{cpu: macho.CpuAmd64, kernel: "Darwin"})
			}

			if platform.kernel == "Linux" {
				version = "24.04"
			}

			evidence := fmt.Sprintf("request=%s\nrun=%d\nattempt=1\ncommit=%s\nhosting=github-hosted\narch=%s\nkernel=%s\nversion=%s\n",
				request, runID, commit, platform.arch, platform.kernel, version)
			valid := nativeSmokeHeader(t, platform)

			const payload = "forge-ci hosted artifact smoke\n"
			for _, tc := range []struct {
				name, evidence, payload string
				executable              []byte
				wantOK                  bool
			}{
				{"exact", evidence, payload, valid, true},
				{"wrong attempt", strings.Replace(evidence, "attempt=1", "attempt=2", 1), payload, valid, false},
				{"wrong hosting", strings.Replace(evidence, "github-hosted", "self-hosted", 1), payload, valid, false},
				{"changed stdout", evidence, payload + "x", valid, false},
				{"wrong executable", evidence, payload, wrong, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var buf bytes.Buffer

					w := zip.NewWriter(&buf)
					for name, data := range map[string][]byte{"runner.txt": []byte(tc.evidence), "payload.txt": []byte(tc.payload), "smoke": tc.executable} {
						file, err := w.Create(name)
						if err != nil {
							t.Fatal(err)
						}

						if _, err := file.Write(data); err != nil {
							t.Fatal(err)
						}
					}

					if err := w.Close(); err != nil {
						t.Fatal(err)
					}

					digest, err := verifyHostedSmokeArchive(buf.Bytes(), runID, commit, request, platform)
					if (err == nil) != tc.wantOK {
						t.Fatalf("verification: %v, want success=%v", err, tc.wantOK)
					}

					if tc.wantOK && digest != fmt.Sprintf("%x", sha256.Sum256(tc.executable)) || !tc.wantOK && digest != "" {
						t.Fatalf("unexpected executable SHA-256 %q", digest)
					}
				})
			}
		})
	}

	if _, ok := nativeHostedTarget("self-hosted"); ok {
		t.Fatal("raw runner label was accepted as a build target")
	}
}

func nativeSmokeHeader(t *testing.T, platform hostedTarget) []byte {
	t.Helper()

	var (
		buf    bytes.Buffer
		header any = [8]uint32{macho.Magic64, uint32(platform.cpu), 0, uint32(macho.TypeExec)}
	)
	if platform.kernel == "Linux" {
		header = elf.Header64{
			Ident: [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
			Type:  uint16(elf.ET_DYN), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT), Entry: 0x1000, Ehsize: 64,
		}
	}

	if err := binary.Write(&buf, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}
