// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

const workerImage = "data.forgejo.org/forgejo/runner:13.2.1@sha256:568cea8c15ddc01fc8f330124892f572af7db37fa28344a2c1914405793bf61d"

type localWorker struct {
	client                *labclient.Client
	driver                *live.ForgejoDriver
	repo                  live.Repo
	base, name, container string
	witnessHash           string
	id                    int64
}

type workerRecord struct {
	ID                        int64
	Name, Status, UUID, Token string
}

func TestRunnerLending_Registration(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			worker, record := registerWorker(t, d)
			worker.refuseSelfRemoval(t, record.Token)
			if len(worker.runs(t, worker.base)) != 0 {
				t.Fatal("unexpected work on a fresh repository")
			}
		})
	}
}

func registerWorker(t *testing.T, d live.ForgeDriver) (*localWorker, workerRecord) {
	t.Helper()
	fj, ok := d.(*live.ForgejoDriver)
	if !ok {
		t.Skip("requires Forgejo ephemeral runners")
	}
	ep := fj.Endpoint()
	client, err := suite.session.Client(ep)
	if err != nil {
		t.Fatal(err)
	}
	repo := live.NewScratchRepo(workContext(t), t, d, "lending", live.RepoOpts{Private: true})
	w := &localWorker{client: client, driver: fj, repo: repo, name: repo.Name + "-worker", base: strings.TrimRight(ep.APIBaseURL, "/") + "/repos/" + repo.Owner + "/" + repo.Name + "/actions"}
	ctx := workContext(t)
	t.Cleanup(func() {
		cleanup, cancel := lanetime.CleanupContext(ctx, time.Minute)
		defer cancel()
		if w.container != "" {
			if _, err := podmanWorker(cleanup, nil, "rm", "--force", "--volumes", w.container); err != nil {
				t.Errorf("worker cleanup: %v", err)
			}
			if ids, err := podmanWorker(cleanup, nil, "ps", "--all", "--filter", "id="+w.container, "--format", "{{.ID}}"); err != nil || ids != "" {
				t.Error("container absence unproven")
			}
		}
		if w.id > 0 {
			w.retire(t, cleanup)
		}
	})
	var record workerRecord
	w.api(t, workContext(t), http.MethodPost, w.base+"/runners", "", map[string]any{"name": w.name, "ephemeral": true}, &record, http.StatusCreated, http.StatusOK)
	if record.ID <= 0 || record.Token == "" || record.UUID == "" {
		t.Fatal("incomplete runner registration")
	}
	w.id = record.ID
	w.observe(t, workContext(t), false)
	t.Logf("repository=%s runner=%d", repo.Name, w.id)

	return w, record
}

func (w *localWorker) api(t *testing.T, ctx context.Context, method, address, credential string, body, out any, allowed ...int) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(data))
		req.ContentLength = int64(len(data))
		req.Header.Set("Content-Type", "application/json")
	}
	if credential == "" {
		w.client.Authorize(req)
	} else {
		req.Header.Set("Authorization", "token "+credential)
	}
	client := http.Client{Transport: w.client.HTTP().Transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if !slices.Contains(allowed, resp.StatusCode) {
		t.Fatalf("%s %s: %s", method, address, resp.Status)
	}
	if out != nil && resp.StatusCode != http.StatusNotFound {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
			t.Fatal(err)
		}
	}

	return resp.StatusCode
}

func (w *localWorker) address() string { return fmt.Sprintf("%s/runners/%d", w.base, w.id) }

func (w *localWorker) observe(t *testing.T, ctx context.Context, allowAbsent bool) string {
	t.Helper()
	var record workerRecord
	status := w.api(t, ctx, http.MethodGet, w.address(), "", nil, &record, http.StatusOK, http.StatusNotFound)
	if allowAbsent && status == http.StatusNotFound {
		return "absent"
	}
	if record.ID != w.id || record.Name != w.name {
		t.Fatal("missing or changed registration identity")
	}

	return record.Status
}

func (w *localWorker) refuseSelfRemoval(t *testing.T, credential string) {
	t.Helper()
	w.api(t, workContext(t), http.MethodDelete, w.address(), credential, nil, nil, http.StatusUnauthorized, http.StatusForbidden)
	w.observe(t, workContext(t), false)
}

func (w *localWorker) retire(t *testing.T, ctx context.Context) {
	t.Helper()
	if w.observe(t, ctx, true) != "absent" {
		w.api(t, ctx, http.MethodDelete, w.address(), "", nil, nil, http.StatusNoContent, http.StatusOK)
	}
	if w.observe(t, ctx, true) != "absent" {
		t.Fatal("registration survived owner cleanup")
	}
}

func podmanWorker(ctx context.Context, input []byte, args ...string) (string, error) {
	call, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(call, "podman", append([]string{"--remote=false"}, args...)...)
	cmd.Env = []string{"LC_ALL=C"}
	for _, key := range []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()

	return strings.TrimSpace(string(out)), err
}

func workerWait(t *testing.T, budget time.Duration, what string, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), budget)
	defer cancel()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

func (w *localWorker) start(t *testing.T, record workerRecord, binary []byte) {
	t.Helper()
	ctx := workContext(t)
	id, err := podmanWorker(ctx, nil, "create", "--pull=never", "--name", w.name, "--network", "host", "--user", "1000:1000", "--cap-drop=all", "--security-opt", "no-new-privileges", "--memory", "512m", "--cpus", "1", "--pids-limit", "128", "--workdir", "/tmp", "--env", "HOME=/tmp/worker", "--env", "SSL_CERT_FILE=/tmp/worker/ca.crt", "--entrypoint", "/bin/sh", workerImage, "-c", `set -eu; umask 077; mkdir /tmp/worker; cd /tmp/worker; while [ ! -f ready ]; do sleep 1; done; exec forgejo-runner one-job --wait --config config.yml`)
	if err != nil || !validHex256(id) {
		t.Fatalf("create worker: %v", err)
	}
	w.container = id
	if _, err = podmanWorker(ctx, nil, "start", id); err != nil {
		t.Fatal(err)
	}
	workerWait(t, 10*time.Second, "worker directory", func() bool {
		_, probeErr := podmanWorker(ctx, nil, "exec", id, "test", "-d", "/tmp/worker")

		return probeErr == nil
	})
	reg, err := json.Marshal(map[string]any{"id": w.id, "uuid": record.UUID, "name": w.name, "token": record.Token, "address": w.driver.Endpoint().WebBaseURL, "labels": []string{w.name + ":host"}, "ephemeral": true})
	if err != nil {
		t.Fatal(err)
	}
	defer clear(reg)
	ca, err := os.ReadFile(suite.session.CAFile())
	if err != nil {
		t.Fatal(err)
	}
	write := func(file string, data []byte) {
		t.Helper()
		if _, writeErr := podmanWorker(ctx, data, "exec", "-i", id, "/bin/sh", "-c", `umask 077; cat > "/tmp/worker/$1"`, "sh", file); writeErr != nil {
			t.Fatalf("stage %s: %v", file, writeErr)
		}
	}
	if binary != nil {
		write("forge-ci", binary)
		if _, err = podmanWorker(ctx, nil, "exec", id, "chmod", "700", "/tmp/worker/forge-ci"); err != nil {
			t.Fatal(err)
		}
	}
	write(".runner", reg)
	witness := []byte(rand.Text())
	w.witnessHash = fmt.Sprintf("%x", sha256.Sum256(witness))
	write("witness", witness)
	write("ca.crt", ca)
	write("config.yml", []byte("runner:\n  file: /tmp/worker/.runner\n  capacity: 1\n  timeout: 2m\n  fetch_interval: 1s\ncache:\n  enabled: false\nhost:\n  workdir_parent: /tmp/worker/work\n"))
	write("ready", []byte("ready\n"))
	workerWait(t, 45*time.Second, "worker online", func() bool {
		state := w.observe(t, ctx, false)

		return state == "idle" || state == "online"
	})
}

func TestRunnerLending_LocalLifecycle(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		for _, scenario := range []string{"job", "artifact", "repository-scope", "idle", "cancel"} {
			t.Run(liveCase(t, string(endpointOf(t, d).Name)+"/"+scenario), func(t *testing.T) {
				if d.Name() != "forgejo" {
					t.Skip("requires Forgejo")
				}
				ctx := workContext(t)
				if value, err := podmanWorker(ctx, nil, "info", "--format", "{{.Host.Security.Rootless}}"); err != nil || value != "true" {
					t.Fatal("requires rootless Podman")
				}
				if _, err := podmanWorker(ctx, nil, "image", "exists", workerImage); err != nil {
					t.Fatalf("requires cached %s", workerImage)
				}
				var binary []byte
				if scenario == "artifact" {
					var err error
					binary, err = os.ReadFile(buildLabCLI(t))
					if err != nil {
						t.Fatal(err)
					}
				}
				w, record := registerWorker(t, d)
				w.start(t, record, binary)
				w.exercise(t, scenario, record.Token)
			})
		}
	}
}

func (w *localWorker) exercise(t *testing.T, scenario, credential string) {
	t.Helper()
	ctx := workContext(t)
	unused := scenario == "idle" || scenario == "cancel"
	if unused {
		if scenario == "idle" {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(2 * time.Minute):
			}
		}
		if _, err := podmanWorker(ctx, nil, "kill", "--signal", "INT", w.container); err != nil {
			t.Fatal(err)
		}
		if len(w.runs(t, w.base)) != 0 {
			t.Fatal("unused worker received work")
		}
	} else {
		w.runJob(t, scenario)
	}
	workerWait(t, 40*time.Second, "worker exit", func() bool {
		state, err := podmanWorker(ctx, nil, "inspect", "--format", "{{.State.Status}}", w.container)

		return err == nil && state == "exited"
	})
	if unused {
		w.refuseSelfRemoval(t, credential)
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(15 * time.Second):
		}
		w.observe(t, ctx, false)

		return
	}
	workerWait(t, 15*time.Second, "automatic retirement", func() bool { return w.observe(t, ctx, true) == "absent" })
}

type workerJob struct {
	ID     int64    `json:"id"`
	Status string   `json:"status"`
	Labels []string `json:"runs_on"`
	Task   *int64   `json:"task_id"`
}

func (w *localWorker) runs(t *testing.T, base string) []struct{ ID int64 } {
	t.Helper()
	var response struct {
		Runs []struct{ ID int64 } `json:"workflow_runs"`
	}
	w.api(t, workContext(t), http.MethodGet, base+"/runs", "", nil, &response, http.StatusOK)
	if response.Runs == nil {
		t.Fatal("missing workflow run list")
	}

	return response.Runs
}

func (w *localWorker) job(t *testing.T, base string, waiting bool) (int64, int64) {
	t.Helper()
	var runID, jobID int64
	workerWait(t, 30*time.Second, "one assigned label", func() bool {
		runs := w.runs(t, base)
		if len(runs) == 0 {
			return false
		}
		if len(runs) != 1 || runs[0].ID <= 0 {
			t.Fatal("expected exactly one lending run")
		}
		runID = runs[0].ID
		var jobs []workerJob
		w.api(t, workContext(t), http.MethodGet, fmt.Sprintf("%s/runs/%d/jobs", base, runID), "", nil, &jobs, http.StatusOK)
		if len(jobs) == 0 {
			return false
		}
		if len(jobs) != 1 || jobs[0].ID <= 0 || !slices.Equal(jobs[0].Labels, []string{w.name}) {
			t.Fatal("wrong job or worker label")
		}
		job := jobs[0]
		jobID = job.ID
		if !validWorkerJob(job, waiting) {
			t.Fatalf("unexpected worker job state: %s", job.Status)
		}

		return true
	})

	return runID, jobID
}

func validWorkerJob(job workerJob, waiting bool) bool {
	if waiting {
		return job.Status == "waiting" && job.Task != nil && *job.Task == 0
	}

	return job.Status == "success" && job.Task != nil && *job.Task > 0
}

func TestOfflineLendingScopeEvidence(t *testing.T) {
	for _, tc := range []struct {
		body             string
		queued, executed bool
	}{
		{`{"status":"waiting","task_id":0}`, true, false},
		{`{"status":"waiting"}`, false, false},
		{`{"status":"waiting","task_id":19}`, false, false},
		{`{"status":"success","task_id":0}`, false, false},
		{`{"status":"success","task_id":19}`, false, true},
		{`{"status":"failure","task_id":19}`, false, false},
	} {
		var job workerJob
		if err := json.Unmarshal([]byte(tc.body), &job); err != nil {
			t.Fatal(err)
		}
		if validWorkerJob(job, true) != tc.queued || validWorkerJob(job, false) != tc.executed {
			t.Errorf("wrong scope verdict: %s", tc.body)
		}
	}
}

func (w *localWorker) runJob(t *testing.T, scenario string) {
	t.Helper()
	ctx := workContext(t)
	body := "on: [push]\njobs:\n  one:\n    runs-on: " + w.name + `
    steps:
      - run: |
          set -eu
          test "$(id -u):$(id -g)" = 1000:1000
          echo '` + w.witnessHash + `  /tmp/worker/witness' | sha256sum -c -
          uname -m
`
	if scenario == "artifact" {
		body += `          mkdir fixture
          printf 'lending-one-job\n' > fixture/result.txt
          SSL_CERT_FILE=/tmp/worker/ca.crt /tmp/worker/forge-ci artifact upload --name lending-result --dir fixture --retention-days 1
`
	}
	trigger := live.Trigger{Kind: live.TriggerPush, Workflow: "lend.yml", BaseBranch: "main", Timeout: 3 * time.Minute, Overlays: map[string]string{".forgejo/workflows/lend.yml": body}}
	if scenario == "repository-scope" {
		other := live.NewScratchRepo(ctx, t, w.driver, "lending-unrelated", live.RepoOpts{Private: true})
		if _, err := w.driver.PushTree(ctx, other, t.TempDir(), trigger); err != nil {
			t.Fatal(err)
		}
		base := strings.Replace(w.base, "/"+w.repo.Name+"/", "/"+other.Name+"/", 1)
		run, job := w.job(t, base, true)
		defer func() {
			if t.Failed() {
				return
			}
			if afterRun, afterJob := w.job(t, base, true); afterRun != run || afterJob != job {
				t.Error("unrelated queued job changed")
			}
		}()
	}
	sha, err := w.driver.PushTree(ctx, w.repo, t.TempDir(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	trigger.HeadSHA = sha
	result, err := w.driver.WaitForRun(ctx, w.repo, trigger)
	if err != nil || !result.Succeeded() {
		t.Fatalf("lent job %s: %s: %v", result.WebURL, result.Conclusion, err)
	}
	run, job := w.job(t, w.base, false)
	if strconv.FormatInt(run, 10) != result.ID {
		t.Fatal("listed lending job belongs to a different run")
	}
	t.Logf("run=%s job=%d runner=%d", result.WebURL, job, w.id)
	if scenario == "artifact" {
		w.verifyArtifact(t, run)
	}
}

func (w *localWorker) verifyArtifact(t *testing.T, run int64) {
	t.Helper()
	var artifacts []struct {
		ID      int64
		Name    string
		Expired *bool
		Size    int64 `json:"size_in_bytes"`
	}
	w.api(t, workContext(t), http.MethodGet, fmt.Sprintf("%s/runs/%d/artifacts", w.base, run), "", nil, &artifacts, http.StatusOK)
	if len(artifacts) != 1 {
		t.Fatal("expected one artifact")
	}
	a := artifacts[0]
	if a.ID <= 0 || a.Expired == nil || *a.Expired || a.Size <= 0 || a.Name != "lending-result" {
		t.Fatal("wrong artifact metadata")
	}
	req, err := http.NewRequestWithContext(workContext(t), http.MethodGet, fmt.Sprintf("%s/artifacts/%d/zip", w.base, a.ID), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	w.client.Authorize(req)
	resp, err := w.client.HTTP().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK || len(data) >= 1<<20 {
		t.Fatal("artifact download failed")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) != 1 || reader.File[0].Name != "result.txt" {
		t.Fatal("wrong archive contents")
	}
	file, err := reader.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	payload, err := io.ReadAll(io.LimitReader(file, 1024))
	if err != nil || string(payload) != "lending-one-job\n" {
		t.Fatal("wrong artifact bytes")
	}
}
