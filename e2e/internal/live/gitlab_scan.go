// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const scanType = "container_scanning"

type scanJob struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Artifacts []struct {
		Type string `json:"file_type"`
		Size int64  `json:"size"`
	} `json:"artifacts"`
}

func scanProducerID(jobs []scanJob, blocking bool) (int64, error) {
	if len(jobs) != 2 {
		return 0, fmt.Errorf("expected two report jobs, got %d: %w", len(jobs), ErrVerification)
	}
	producer, witness := jobs[0], jobs[1]
	if witness.Name == "Images: publish" {
		producer, witness = witness, producer
	}
	producerStatus, witnessStatus := conclusionSuccess, conclusionSuccess
	if blocking {
		producerStatus, witnessStatus = gitlabFailed, jobSkipped
	}
	if producer.ID <= 0 || producer.Name != "Images: publish" || producer.Status != producerStatus || witness.Name != "downstream" || witness.Status != witnessStatus {
		return 0, fmt.Errorf("producer=%s:%s downstream=%s:%s: %w", producer.Name, producer.Status, witness.Name, witness.Status, ErrVerification)
	}

	return producer.nativeID()
}

func (producer scanJob) nativeID() (int64, error) {
	for _, artifact := range producer.Artifacts {
		if artifact.Type == scanType && artifact.Size > 0 {
			return producer.ID, nil
		}
	}

	return 0, fmt.Errorf("job %d missing native scan artifact: %w", producer.ID, ErrVerification)
}

// VerifyScanUpload checks both job outcomes, the native type and the producer's
// archived bytes. This evidence alone does not establish server ingestion.
func (d *GitLabDriver) VerifyScanUpload(ctx context.Context, repo Repo, pipeline string, reports map[string]string, blocking bool) (int64, error) {
	base := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	var jobs []scanJob
	if err := labGetJSON(ctx, d.client, base+"/pipelines/"+pipeline+"/jobs?per_page=100", &jobs); err != nil {
		return 0, err
	}
	id, err := scanProducerID(jobs, blocking)
	if err != nil {
		return 0, err
	}
	for file, want := range reports {
		body, readErr := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/artifacts/_release-image-scans/%s", base, id, file), 1<<20)
		if readErr != nil {
			return 0, readErr
		}
		if body != want {
			return 0, fmt.Errorf("job %d changed %s: %w", id, file, ErrVerification)
		}
	}

	return id, nil
}

type scanFinding struct {
	UUID     string `json:"uuid"`
	Report   string `json:"report_type"`
	Severity string `json:"severity"`
	Scanner  struct {
		ID string `json:"external_id"`
	} `json:"scanner"`
	Project struct {
		ID int64 `json:"id"`
	} `json:"project"`
	Identifiers []struct {
		Type string `json:"external_type"`
		ID   string `json:"external_id"`
	} `json:"identifiers"`
	Location struct {
		Image      string `json:"image"`
		OS         string `json:"operating_system"`
		Dependency struct {
			Package struct {
				Name string `json:"name"`
			} `json:"package"`
			Version string `json:"version"`
		} `json:"dependency"`
	} `json:"location"`
}

func (f scanFinding) matches(project int64, image string) bool {
	loc := f.Location
	if f.Project.ID != project || f.Report != scanType || f.Scanner.ID != "trivy" || !strings.EqualFold(f.Severity, "critical") || loc.Image != image || loc.OS != "unknown" || loc.Dependency.Package.Name != "log4j-core" || loc.Dependency.Version != "2.14.1" {
		return false
	}

	return f.hasFixtureCVE()
}

func (f scanFinding) hasFixtureCVE() bool {
	for _, id := range f.Identifiers {
		if id.Type == "cve" && id.ID == "CVE-2021-44228" {
			return true
		}
	}

	return false
}

// ScanFinding waits for the server-assigned UUID on this precise pipeline.
func (d *GitLabDriver) ScanFinding(ctx context.Context, project int64, pipeline, image string) (string, error) {
	id, err := strconv.ParseInt(pipeline, 10, 64)
	if err != nil || id <= 0 || project <= 0 || image == "" {
		return "", ErrMissingInput
	}
	base := fmt.Sprintf("%s/projects/%d/vulnerability_findings?pipeline_id=%d&report_type=%s&scope=all&per_page=100&page=", strings.TrimRight(d.endpoint.APIBaseURL, "/"), project, id, scanType)
	var uuid string
	err = observeLab(ctx, func() (bool, error) {
		var lookupErr error
		uuid, lookupErr = d.findScan(ctx, base, project, image)

		return uuid != "", lookupErr
	})

	return uuid, err
}

func (d *GitLabDriver) findScan(ctx context.Context, base string, project int64, image string) (string, error) {
	for page := 1; page <= 100; page++ {
		findings, next, pageErr := d.scanPage(ctx, base+strconv.Itoa(page))
		if pageErr != nil {
			return "", pageErr
		}
		for _, finding := range findings {
			if finding.matches(project, image) {
				if strings.TrimSpace(finding.UUID) == "" || len(finding.UUID) > 128 {
					return "", ErrVerification
				}

				return finding.UUID, nil
			}
		}
		if next == "" {
			return "", nil
		}
		if next != strconv.Itoa(page+1) {
			return "", ErrVerification
		}
	}

	return "", ErrVerification
}

func (d *GitLabDriver) scanPage(ctx context.Context, address string) ([]scanFinding, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, "", err
	}
	d.client.Authorize(req)
	resp, err := d.client.HTTP().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return nil, "", fmt.Errorf("findings HTTP %d: %w", resp.StatusCode, ErrUnsupported)
	case http.StatusOK:
	default:
		return nil, "", fmt.Errorf("findings HTTP %d: %w", resp.StatusCode, ErrHTTPStatus)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, "", err
	}
	var findings []scanFinding
	if len(body) > 4<<20 || json.Unmarshal(body, &findings) != nil || findings == nil {
		return nil, "", ErrVerification
	}

	return findings, resp.Header.Get("X-Next-Page"), nil
}
