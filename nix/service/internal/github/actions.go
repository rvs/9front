package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Run is a workflow run.
type Run struct {
	ID           int64
	RunAttempt   int
	Name         string
	Event        string // push, pull_request, ...
	Status       string // queued, in_progress, completed, ...
	Conclusion   string // success, failure, ...; empty until completed
	HeadSHA      string
	HeadBranch   string
	HeadRepo     string // full name of the repository the head commit is in; a fork's for fork PRs
	Repo         string // full name of the repository the run belongs to
	PullRequests []RunPR
	CreatedAt    time.Time
	UpdatedAt    time.Time
	HTMLURL      string
	DisplayTitle string
}

// RunPR is a pull request a run belongs to.  GitHub lists only pull
// requests whose head is in the run's own repository, so a run for a
// pull request from a fork has none.
type RunPR struct {
	Number  int
	HeadSHA string
	HeadRef string
	BaseRef string
}

// FromFork reports whether the run's head commit is in another
// repository than the run.
func (r *Run) FromFork() bool { return r.HeadRepo != "" && r.HeadRepo != r.Repo }

func (r *Run) UnmarshalJSON(b []byte) error {
	var w struct {
		ID           int64    `json:"id"`
		RunAttempt   int      `json:"run_attempt"`
		Name         string   `json:"name"`
		Event        string   `json:"event"`
		Status       string   `json:"status"`
		Conclusion   *string  `json:"conclusion"`
		HeadSHA      string   `json:"head_sha"`
		HeadBranch   string   `json:"head_branch"`
		HeadRepo     *repoRef `json:"head_repository"`
		Repo         *repoRef `json:"repository"`
		PullRequests []struct {
			Number int    `json:"number"`
			Head   gitRef `json:"head"`
			Base   gitRef `json:"base"`
		} `json:"pull_requests"`
		CreatedAt    time.Time `json:"created_at"`
		UpdatedAt    time.Time `json:"updated_at"`
		HTMLURL      string    `json:"html_url"`
		DisplayTitle string    `json:"display_title"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*r = Run{
		ID: w.ID, RunAttempt: w.RunAttempt, Name: w.Name, Event: w.Event, Status: w.Status,
		Conclusion: deref(w.Conclusion), HeadSHA: w.HeadSHA, HeadBranch: w.HeadBranch,
		HeadRepo: w.HeadRepo.fullName(), Repo: w.Repo.fullName(),
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, HTMLURL: w.HTMLURL, DisplayTitle: w.DisplayTitle,
	}
	for _, pr := range w.PullRequests {
		r.PullRequests = append(r.PullRequests, RunPR{Number: pr.Number, HeadSHA: pr.Head.SHA, HeadRef: pr.Head.Ref, BaseRef: pr.Base.Ref})
	}
	return nil
}

type repoRef struct {
	FullName string `json:"full_name"`
}

func (r *repoRef) fullName() string {
	if r == nil {
		return ""
	}
	return r.FullName
}

type gitRef struct {
	Ref  string   `json:"ref"`
	SHA  string   `json:"sha"`
	Repo *repoRef `json:"repo"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// RunFilter narrows ListRuns.
type RunFilter struct {
	Status       string    // e.g. "completed"; empty for all
	CreatedSince time.Time // zero for all
	MaxPages     int       // 0 for the client's MaxPages
}

// ListRuns lists the runs of a workflow, newest first.  workflow is the
// workflow's file name, e.g. "kernel.yml", or its ID.
func (c *Client) ListRuns(ctx context.Context, workflow string, f RunFilter) ([]Run, error) {
	q := url.Values{}
	if f.Status != "" {
		q.Set("status", f.Status)
	}
	if !f.CreatedSince.IsZero() {
		q.Set("created", ">="+timeParam(f.CreatedSince))
	}
	type page struct {
		Runs []Run `json:"workflow_runs"`
	}
	return paginate(ctx, c, c.repoPath("actions", "workflows", workflow, "runs"), q, f.MaxPages,
		func(p *page) []Run { return p.Runs })
}

// GetRun returns one workflow run.
func (c *Client) GetRun(ctx context.Context, id int64) (Run, error) {
	var r Run
	_, err := c.call(ctx, "GET", c.repoPath("actions", "runs", itoa(id)), nil, &r)
	return r, err
}

// Artifact is a workflow run's artifact.
type Artifact struct {
	ID          int64
	Name        string
	SizeInBytes int64 // of the zip
	Expired     bool
	Digest      string // e.g. "sha256:..." of the zip; empty for old artifacts
	CreatedAt   time.Time
	ExpiresAt   time.Time
	WorkflowRun ArtifactRun
}

// ArtifactRun is the run that made an artifact.
type ArtifactRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	HeadBranch string `json:"head_branch"`
}

func (a *Artifact) UnmarshalJSON(b []byte) error {
	var w struct {
		ID          int64        `json:"id"`
		Name        string       `json:"name"`
		SizeInBytes int64        `json:"size_in_bytes"`
		Expired     bool         `json:"expired"`
		Digest      *string      `json:"digest"`
		CreatedAt   *time.Time   `json:"created_at"`
		ExpiresAt   *time.Time   `json:"expires_at"`
		WorkflowRun *ArtifactRun `json:"workflow_run"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*a = Artifact{ID: w.ID, Name: w.Name, SizeInBytes: w.SizeInBytes, Expired: w.Expired, Digest: deref(w.Digest)}
	if w.CreatedAt != nil {
		a.CreatedAt = *w.CreatedAt
	}
	if w.ExpiresAt != nil {
		a.ExpiresAt = *w.ExpiresAt
	}
	if w.WorkflowRun != nil {
		a.WorkflowRun = *w.WorkflowRun
	}
	return nil
}

// ListArtifacts lists a run's artifacts.
func (c *Client) ListArtifacts(ctx context.Context, runID int64) ([]Artifact, error) {
	type page struct {
		Artifacts []Artifact `json:"artifacts"`
	}
	return paginate(ctx, c, c.repoPath("actions", "runs", itoa(runID), "artifacts"), nil, 0,
		func(p *page) []Artifact { return p.Artifacts })
}

// DownloadArtifact writes an artifact's zip to w and returns the number
// of bytes written.  It fails, having written at most max bytes, if the
// zip is larger than max.
//
// The API answers with a redirect to a signed blob storage URL.  That
// redirect is followed here rather than by net/http so that the
// request to blob storage carries no Authorization header, whatever
// host it is on.
func (c *Client) DownloadArtifact(ctx context.Context, artifactID int64, w io.Writer, max int64) (int64, error) {
	if max <= 0 {
		return 0, errors.New("github: download artifact: max must be positive")
	}
	req, err := c.newRequest(ctx, "GET", c.repoPath("actions", "artifacts", itoa(artifactID), "zip"), nil)
	if err != nil {
		return 0, err
	}
	noFollow := *c.httpClient()
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.send(req, &noFollow)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode <= 299:
		// Served directly; not what GitHub does today.
		n, err := copyMax(w, resp, max)
		if err != nil {
			return n, fmt.Errorf("github: download artifact %d: %w", artifactID, err)
		}
		return n, nil
	case resp.StatusCode < 300 || resp.StatusCode > 399:
		return 0, parseError(resp, c.now())
	}
	loc, err := resp.Location()
	if err != nil {
		return 0, fmt.Errorf("github: download artifact %d: %d without a usable Location", artifactID, resp.StatusCode)
	}
	if loc.Scheme != "https" && loc.Scheme != "http" {
		return 0, fmt.Errorf("github: download artifact %d: redirect to a %q URL", artifactID, loc.Scheme)
	}

	// A fresh request: no Authorization, no GitHub headers.
	breq, err := http.NewRequestWithContext(ctx, "GET", loc.String(), nil)
	if err != nil {
		return 0, fmt.Errorf("github: download artifact %d: %w", artifactID, redactURL(err))
	}
	ua := c.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	breq.Header.Set("User-Agent", ua)
	bresp, err := c.httpClient().Do(breq)
	if err != nil {
		return 0, fmt.Errorf("github: download artifact %d: %w", artifactID, redactURL(err))
	}
	defer bresp.Body.Close()
	if bresp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(bresp.Body, maxErrorBody))
		return 0, fmt.Errorf("github: download artifact %d from %s: %s: %s", artifactID, loc.Host, bresp.Status,
			truncateHead(strings.TrimSpace(string(body)), maxErrorMessage))
	}
	n, err := copyMax(w, bresp, max)
	if err != nil {
		return n, fmt.Errorf("github: download artifact %d: %w", artifactID, err)
	}
	return n, nil
}

// copyMax copies resp's body to w, failing if it is longer than max.
func copyMax(w io.Writer, resp *http.Response, max int64) (int64, error) {
	if resp.ContentLength > max {
		return 0, fmt.Errorf("size %d exceeds limit of %d bytes", resp.ContentLength, max)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max))
	if err != nil {
		return n, redactURL(err)
	}
	if m, _ := io.CopyN(io.Discard, resp.Body, 1); m > 0 {
		return n, fmt.Errorf("size exceeds limit of %d bytes", max)
	}
	return n, nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
