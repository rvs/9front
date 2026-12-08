package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"
	"unicode/utf8"
)

// MaxOutputBytes is GitHub's limit on a check run's output summary and
// text, documented as 65535 characters; counting bytes is safe.
const MaxOutputBytes = 65535

const (
	truncatedHead = "\n…(truncated)"
	truncatedTail = "…(truncated)\n"
)

// CheckRun is the body of a check run create or update request.  Empty
// fields are not sent.
type CheckRun struct {
	Name    string
	HeadSHA string // create only; GitHub does not let an update change it
	// Status is queued, in_progress or completed.
	Status string
	// Conclusion is success, failure, neutral, cancelled, skipped,
	// timed_out or action_required.  It is only sent with status
	// completed or no status; sending it completes the run.
	Conclusion  string
	ExternalID  string
	DetailsURL  string
	StartedAt   *time.Time
	CompletedAt *time.Time
	Output      *CheckOutput
}

// CheckOutput is what the check run page shows, in Markdown.  Summary
// and Text are truncated to MaxOutputBytes: Summary keeps its head and
// Text its tail, where a console log's verdict and panic are.
type CheckOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Text    string `json:"text,omitempty"`
}

var (
	checkStatuses    = set("queued", "in_progress", "completed")
	checkConclusions = set("success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required")
)

func set(s ...string) map[string]bool {
	m := make(map[string]bool)
	for _, x := range s {
		m[x] = true
	}
	return m
}

type checkRunBody struct {
	Name        string       `json:"name,omitempty"`
	HeadSHA     string       `json:"head_sha,omitempty"`
	Status      string       `json:"status,omitempty"`
	Conclusion  string       `json:"conclusion,omitempty"`
	ExternalID  string       `json:"external_id,omitempty"`
	DetailsURL  string       `json:"details_url,omitempty"`
	StartedAt   string       `json:"started_at,omitempty"`
	CompletedAt string       `json:"completed_at,omitempty"`
	Output      *CheckOutput `json:"output,omitempty"`
}

// body validates cr and returns the request body for it.
func (cr *CheckRun) body(create bool) (*checkRunBody, error) {
	if create && (cr.Name == "" || cr.HeadSHA == "") {
		return nil, errors.New("github: check run needs Name and HeadSHA")
	}
	if cr.Status != "" && !checkStatuses[cr.Status] {
		return nil, fmt.Errorf("github: check run: bad status %q", cr.Status)
	}
	if cr.Conclusion != "" && !checkConclusions[cr.Conclusion] {
		return nil, fmt.Errorf("github: check run: bad conclusion %q", cr.Conclusion)
	}
	b := &checkRunBody{
		Name: cr.Name, Status: cr.Status, Conclusion: cr.Conclusion,
		ExternalID: cr.ExternalID, DetailsURL: cr.DetailsURL,
		StartedAt: isoTime(cr.StartedAt), CompletedAt: isoTime(cr.CompletedAt),
	}
	if create {
		b.HeadSHA = cr.HeadSHA
	}
	if cr.Status != "" && cr.Status != "completed" {
		b.Conclusion = ""
	}
	if cr.Status == "completed" && b.Conclusion == "" {
		return nil, errors.New("github: check run: status completed needs a conclusion")
	}
	if o := cr.Output; o != nil {
		if o.Title == "" || o.Summary == "" {
			return nil, errors.New("github: check run output needs Title and Summary")
		}
		b.Output = &CheckOutput{
			Title:   o.Title,
			Summary: truncateHead(o.Summary, MaxOutputBytes),
			Text:    truncateTail(o.Text, MaxOutputBytes),
		}
	}
	return b, nil
}

func isoTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return timeParam(*t)
}

// CreateCheckRun creates a check run and returns its ID.
func (c *Client) CreateCheckRun(ctx context.Context, cr CheckRun) (int64, error) {
	b, err := cr.body(true)
	if err != nil {
		return 0, err
	}
	var resp struct {
		ID int64 `json:"id"`
	}
	if _, err := c.call(ctx, "POST", c.repoPath("check-runs"), b, &resp); err != nil {
		return 0, err
	}
	return resp.ID, nil
}

// UpdateCheckRun updates check run id with cr's non-empty fields.
func (c *Client) UpdateCheckRun(ctx context.Context, id int64, cr CheckRun) error {
	b, err := cr.body(false)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "PATCH", c.repoPath("check-runs", itoa(id)), b, nil)
	return err
}

// CheckRunInfo is an existing check run.
type CheckRunInfo struct {
	ID          int64
	Name        string
	HeadSHA     string
	Status      string
	Conclusion  string
	ExternalID  string
	StartedAt   time.Time
	CompletedAt time.Time
	AppID       int64 // the app that created it
	HTMLURL     string
	DetailsURL  string
}

func (ci *CheckRunInfo) UnmarshalJSON(b []byte) error {
	var w struct {
		ID          int64      `json:"id"`
		Name        string     `json:"name"`
		HeadSHA     string     `json:"head_sha"`
		Status      string     `json:"status"`
		Conclusion  *string    `json:"conclusion"`
		ExternalID  *string    `json:"external_id"`
		StartedAt   *time.Time `json:"started_at"`
		CompletedAt *time.Time `json:"completed_at"`
		App         *struct {
			ID int64 `json:"id"`
		} `json:"app"`
		HTMLURL    *string `json:"html_url"`
		DetailsURL *string `json:"details_url"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*ci = CheckRunInfo{
		ID: w.ID, Name: w.Name, HeadSHA: w.HeadSHA, Status: w.Status,
		Conclusion: deref(w.Conclusion), ExternalID: deref(w.ExternalID),
		HTMLURL: deref(w.HTMLURL), DetailsURL: deref(w.DetailsURL),
	}
	if w.StartedAt != nil {
		ci.StartedAt = *w.StartedAt
	}
	if w.CompletedAt != nil {
		ci.CompletedAt = *w.CompletedAt
	}
	if w.App != nil {
		ci.AppID = w.App.ID
	}
	return nil
}

// ListCheckRuns lists the check runs on commit sha, all of them, not
// only each name's latest.  An empty checkName lists every name.
func (c *Client) ListCheckRuns(ctx context.Context, sha, checkName string) ([]CheckRunInfo, error) {
	q := url.Values{"filter": {"all"}}
	if checkName != "" {
		q.Set("check_name", checkName)
	}
	type page struct {
		CheckRuns []CheckRunInfo `json:"check_runs"`
	}
	return paginate(ctx, c, c.repoPath("commits", sha, "check-runs"), q, 0,
		func(p *page) []CheckRunInfo { return p.CheckRuns })
}

// truncateHead returns s cut to at most n bytes on a UTF-8 boundary,
// keeping the head and marking the cut at the end.
func truncateHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	mark := truncatedHead
	if n < 2*len(mark) {
		mark = ""
	}
	cut := n - len(mark)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

// truncateTail returns s cut to at most n bytes on a UTF-8 boundary,
// keeping the tail and marking the cut at the start.
func truncateTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	mark := truncatedTail
	if n < 2*len(mark) {
		mark = ""
	}
	cut := len(s) - (n - len(mark))
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return mark + s[cut:]
}
