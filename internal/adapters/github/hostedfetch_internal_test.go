// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package github

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/google/go-github/v91/github"

	"github.com/diggsweden/forge-ci/internal/domain/build"
)

func TestHostedFetchBindsRunAndVerifiesBlob(t *testing.T) {
	const (
		signed = "https://test.blob.core.windows.net/one.zip?sig=private-canary"
		path   = "/repos/example-org/lender/actions"
	)

	commit, nonce := strings.Repeat("a", 40), strings.Repeat("b", 32)

	for _, scenario := range []string{"verified", "pending", "wrong commit", "wrong job commit", "rerun", "wrong architecture", "wrong digest", "redirect", "wrong evidence", "wrong CPU", "unexpected path",
		"project verified", "project wrong plan", "project wrong binary", "project unexpected path"} {
		t.Run(scenario, func(t *testing.T) {
			receipt := HostedSmokeReceipt{Repository: "example-org/lender", RepositoryID: 9, Commit: commit, Target: "darwin/arm64", RequestID: nonce, RunID: 12, WorkflowID: 13}
			workflowPath, title, job, artifact := hostedSmokePath, "Forge CI hosted smoke "+nonce, "Forge CI hosted artifact round trip", "hosted-smoke-"+nonce

			var (
				plan       *build.HostedMacOSPlan
				body, want []byte
			)

			if strings.HasPrefix(scenario, "project ") {
				receipt.PlanSHA256 = strings.Repeat("d", 64)
				workflowPath, title, job, artifact = hostedProjectPath, "Forge CI project "+nonce+" "+receipt.PlanSHA256, "Forge CI hosted project build", "hosted-project-"+nonce
				plan = &build.HostedMacOSPlan{Request: build.HostedMacOSRequest{Target: receipt.Target, MacOSMinimum: "13.0"}}

				body, want = hostedProjectTestZIP(t, scenario)
				if scenario == "project wrong binary" {
					plan.Request.ExpectedSHA256 = strings.Repeat("e", 64)
				}
			} else {
				body = hostedTestZIP(t, receipt, scenario)
				want = body
			}

			reads, blobs := 0, 0

			api, err := sdk.NewClient(sdk.WithAuthToken("read-token"), sdk.WithTransport(contractTransport(func(req *http.Request) (*http.Response, error) {
				reads++

				if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer read-token" {
					t.Fatalf("unexpected non-read or unauthenticated API request")
				}

				var value any

				status := http.StatusOK
				headers := make(http.Header)

				switch req.URL.Path {
				case path + "/runs/12":
					head, attempt, state := commit, 1, "completed"

					switch scenario {
					case "pending":
						state = "queued"
					case "wrong commit":
						head = strings.Repeat("c", 40)
					case "rerun":
						attempt = 2
					case "project wrong plan":
						title = "Forge CI project " + nonce + " " + strings.Repeat("e", 64)
					}

					value = map[string]any{"id": 12, "workflow_id": 13, "repository": map[string]any{"id": 9, "full_name": receipt.Repository}, "run_attempt": attempt, "head_sha": head,
						"path": workflowPath, "event": "workflow_dispatch", "display_title": title, "status": state, "conclusion": "success"}
				case path + "/runs/12/attempts/1/jobs":
					label, head := "macos-15", commit
					if scenario == "wrong architecture" {
						label = "macos-15-intel"
					}

					if scenario == "wrong job commit" {
						head = strings.Repeat("c", 40)
					}

					value = map[string]any{"total_count": 1, "jobs": []map[string]any{{"id": 14, "run_id": 12, "run_attempt": 1, "name": job, "head_sha": head,
						"status": "completed", "conclusion": "success", "labels": []string{label}, "runner_group_name": "GitHub Actions"}}}
				case path + "/runs/12/artifacts":
					digest := fmt.Sprintf("%x", sha256.Sum256(body))
					if scenario == "wrong digest" {
						digest = strings.Repeat("d", 64)
					}

					value = map[string]any{"total_count": 1, "artifacts": []map[string]any{{"id": 15, "name": artifact, "expired": false,
						"digest": "sha256:" + digest, "size_in_bytes": len(body)}}}
				case path + "/artifacts/15/zip":
					status = http.StatusFound

					headers.Set("Location", signed)
				default:
					t.Fatalf("unexpected endpoint %s", req.URL.Path)
				}

				data, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}

				return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(string(data))), Request: req}, nil
			})))
			if err != nil {
				t.Fatal(err)
			}

			blob := &http.Client{Transport: contractTransport(func(req *http.Request) (*http.Response, error) {
				blobs++

				if req.URL.String() != signed || req.Header.Get("Authorization") != "" {
					t.Fatal("unexpected blob request or forwarded credential")
				}

				status := http.StatusOK
				headers := make(http.Header)

				if scenario == "redirect" {
					status = http.StatusTemporaryRedirect

					headers.Set("Location", "https://other.invalid")
				}

				return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
			})}

			got, data, err := readHostedResult(t.Context(), api, blob, receipt, plan)
			if scenario == "verified" || scenario == "project verified" {
				if err != nil || !bytes.Equal(data, want) || got.ArtifactID != 15 || got.JobID != 14 || got.Attempt != 1 || got.BinarySHA256 == "" || reads != 4 || blobs != 1 {
					t.Fatalf("got %+v, %v; reads=%d blobs=%d", got, err, reads, blobs)
				}

				return
			}

			if err == nil || len(data) != 0 || strings.Contains(err.Error(), "private-canary") {
				t.Fatalf("unverified data or unsafe diagnostic: %v", err)
			}

			wantBlobs := 0

			switch scenario {
			case "redirect", "wrong digest", "wrong evidence", "wrong CPU", "unexpected path", "project wrong binary", "project unexpected path":
				wantBlobs = 1
			}

			if blobs != wantBlobs {
				t.Fatalf("blob requests=%d, want %d", blobs, wantBlobs)
			}
		})
	}
}

func hostedProjectTestZIP(t *testing.T, scenario string) ([]byte, []byte) {
	t.Helper()

	var payload bytes.Buffer
	// Mach-O header and LC_VERSION_MIN_MACOSX for arm64/macOS 13.
	for _, word := range []uint32{macho.Magic64, uint32(macho.CpuArm64), 0, uint32(macho.TypeExec), 1, 16, 0, 0, 0x24, 16, 13 << 16, 0} {
		if err := binary.Write(&payload, binary.LittleEndian, word); err != nil {
			t.Fatal(err)
		}
	}

	name := "binary"
	if scenario == "project unexpected path" {
		name = "../binary"
	}

	var buf bytes.Buffer

	z := zip.NewWriter(&buf)

	f, err := z.Create(name)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.Write(payload.Bytes()); err != nil {
		t.Fatal(err)
	}

	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes(), payload.Bytes()
}

func hostedTestZIP(t *testing.T, receipt HostedSmokeReceipt, scenario string) []byte {
	t.Helper()

	arch := macho.CpuArm64
	if scenario == "wrong CPU" {
		arch = macho.CpuAmd64
	}

	binaryHeader := make([]byte, 32)
	binary.LittleEndian.PutUint32(binaryHeader, macho.Magic64)
	binary.LittleEndian.PutUint32(binaryHeader[4:], uint32(arch))
	binary.LittleEndian.PutUint32(binaryHeader[12:], uint32(macho.TypeExec))

	nonce := receipt.RequestID
	if scenario == "wrong evidence" {
		nonce = strings.Repeat("d", 32)
	}

	binaryName := "smoke"
	if scenario == "unexpected path" {
		binaryName = "../smoke"
	}

	var buffer bytes.Buffer

	w := zip.NewWriter(&buffer)
	for name, data := range map[string][]byte{
		binaryName: binaryHeader, "payload.txt": []byte("forge-ci hosted artifact smoke\n"),
		"runner.txt": fmt.Appendf(nil, "request=%s\nrun=%d\nattempt=1\ncommit=%s\nhosting=github-hosted\narch=arm64\nkernel=Darwin\nversion=15.8.2\n", nonce, receipt.RunID, receipt.Commit),
	} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

func TestHostedFetchWaitRetriesOnlyPending(t *testing.T) {
	calls := 0

	_, _, err := fetchHostedUntil(t.Context(), true, time.Nanosecond, func(context.Context) (HostedArtifactReceipt, []byte, error) {
		calls++
		if calls == 1 {
			return HostedArtifactReceipt{}, nil, errHostedRunPending
		}

		return HostedArtifactReceipt{}, nil, io.ErrUnexpectedEOF
	})
	if calls != 2 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("wait retried a terminal failure: calls=%d err=%v", calls, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, _, err = fetchHostedUntil(ctx, true, time.Hour, func(context.Context) (HostedArtifactReceipt, []byte, error) {
		cancel()

		return HostedArtifactReceipt{}, nil, errHostedRunPending
	})
	if err == nil || !strings.Contains(err.Error(), "do not redispatch") {
		t.Fatalf("cancelled wait did not identify recovery: %v", err)
	}
}
