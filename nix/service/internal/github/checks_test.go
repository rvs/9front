package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// bodyRecorder records the JSON bodies a handler receives.
type bodyRecorder struct {
	t      *testing.T
	bodies []map[string]any
	raw    []string
}

func (b *bodyRecorder) read(r *http.Request) map[string]any {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		b.t.Errorf("Content-Type = %q", ct)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		b.t.Fatalf("body %q: %v", data, err)
	}
	b.bodies = append(b.bodies, m)
	b.raw = append(b.raw, string(data))
	return m
}

func TestCreateCheckRun(t *testing.T) {
	rec := &bodyRecorder{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/o/r/check-runs", func(w http.ResponseWriter, r *http.Request) {
		rec.read(r)
		w.WriteHeader(201)
		fmt.Fprint(w, `{"id":4242,"name":"bvf-boot","status":"queued"}`)
	})
	c, _ := newTestClient(t, mux)
	ctx := context.Background()

	id, err := c.CreateCheckRun(ctx, CheckRun{Name: "bvf-boot", HeadSHA: "abc", Status: "queued", ExternalID: "run-1001-1"})
	if err != nil {
		t.Fatal(err)
	}
	if id != 4242 {
		t.Fatalf("id = %d", id)
	}
	want := map[string]any{"name": "bvf-boot", "head_sha": "abc", "status": "queued", "external_id": "run-1001-1"}
	if !reflect.DeepEqual(rec.bodies[0], want) {
		t.Fatalf("body = %s", rec.raw[0])
	}

	start := time.Date(2026, 12, 2, 11, 0, 0, 123456789, time.FixedZone("CET", 3600))
	done := start.Add(90 * time.Second)
	_, err = c.CreateCheckRun(ctx, CheckRun{
		Name: "bvf-boot", HeadSHA: "abc", Status: "completed", Conclusion: "failure",
		DetailsURL: "https://lab.example/jobs/1", StartedAt: &start, CompletedAt: &done,
		Output: &CheckOutput{Title: "Kernel panicked", Summary: "panic: fault", Text: "```\nconsole\n```"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want = map[string]any{
		"name": "bvf-boot", "head_sha": "abc", "status": "completed", "conclusion": "failure",
		"details_url":  "https://lab.example/jobs/1",
		"started_at":   "2026-12-02T10:00:00Z",
		"completed_at": "2026-12-02T10:01:30Z",
		"output":       map[string]any{"title": "Kernel panicked", "summary": "panic: fault", "text": "```\nconsole\n```"},
	}
	if !reflect.DeepEqual(rec.bodies[1], want) {
		t.Fatalf("body = %s", rec.raw[1])
	}
}

func TestCreateCheckRunValidates(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent: %s %s", r.Method, r.URL)
	})
	c, _ := newTestClient(t, mux)
	for _, cr := range []CheckRun{
		{HeadSHA: "abc"},
		{Name: "n"},
		{Name: "n", HeadSHA: "abc", Status: "done"},
		{Name: "n", HeadSHA: "abc", Status: "completed", Conclusion: "great"},
		{Name: "n", HeadSHA: "abc", Status: "completed"}, // completed needs a conclusion
		{Name: "n", HeadSHA: "abc", Output: &CheckOutput{Summary: "no title"}},
		{Name: "n", HeadSHA: "abc", Output: &CheckOutput{Title: "no summary"}},
	} {
		if _, err := c.CreateCheckRun(context.Background(), cr); err == nil {
			t.Errorf("%+v: no error", cr)
		}
	}
}

func TestUpdateCheckRun(t *testing.T) {
	rec := &bodyRecorder{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /repos/o/r/check-runs/4242", func(w http.ResponseWriter, r *http.Request) {
		rec.read(r)
		fmt.Fprint(w, `{"id":4242}`)
	})
	c, _ := newTestClient(t, mux)
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	// The conclusion of a run that is not completed is dropped, and
	// head_sha cannot be changed by PATCH, so it is not sent.
	err := c.UpdateCheckRun(context.Background(), 4242, CheckRun{
		Name: "bvf-boot", HeadSHA: "abc", Status: "in_progress", Conclusion: "success", StartedAt: &start,
		Output: &CheckOutput{Title: "Booting", Summary: "Power cycling the board"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name": "bvf-boot", "status": "in_progress", "started_at": "2026-12-02T10:00:00Z",
		"output": map[string]any{"title": "Booting", "summary": "Power cycling the board"},
	}
	if !reflect.DeepEqual(rec.bodies[0], want) {
		t.Fatalf("body = %s", rec.raw[0])
	}

	// A conclusion alone completes the run.
	if err := c.UpdateCheckRun(context.Background(), 4242, CheckRun{Conclusion: "timed_out"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.bodies[1], map[string]any{"conclusion": "timed_out"}) {
		t.Fatalf("body = %s", rec.raw[1])
	}
}

func TestCheckRunOutputTruncated(t *testing.T) {
	rec := &bodyRecorder{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /repos/o/r/check-runs/1", func(w http.ResponseWriter, r *http.Request) {
		rec.read(r)
		fmt.Fprint(w, `{"id":1}`)
	})
	c, _ := newTestClient(t, mux)
	summary := "HEAD" + strings.Repeat("€", 30000) + "TAIL"
	text := "HEAD" + strings.Repeat("é", 40000) + "panic: END"
	out := &CheckOutput{Title: "t", Summary: summary, Text: text}
	if err := c.UpdateCheckRun(context.Background(), 1, CheckRun{Output: out}); err != nil {
		t.Fatal(err)
	}
	if out.Summary != summary || out.Text != text {
		t.Fatal("caller's output modified")
	}
	o := rec.bodies[0]["output"].(map[string]any)
	s, x := o["summary"].(string), o["text"].(string)
	if len(s) > MaxOutputBytes || !strings.HasPrefix(s, "HEAD€") || !strings.HasSuffix(s, "(truncated)") {
		t.Fatalf("summary: %d bytes, %q...%q", len(s), s[:10], s[len(s)-20:])
	}
	if len(x) > MaxOutputBytes || !strings.HasSuffix(x, "é"+"panic: END") || !strings.HasPrefix(x, "…(truncated)") {
		t.Fatalf("text: %d bytes, %q...%q", len(x), x[:20], x[len(x)-20:])
	}
	if !utf8.ValidString(rec.raw[0]) || strings.Contains(rec.raw[0], `\ufffd`) || strings.ContainsRune(rec.raw[0], utf8.RuneError) {
		t.Fatal("cut inside a UTF-8 sequence")
	}
}

func TestTruncate(t *testing.T) {
	for _, s := range []string{"", "abc", strings.Repeat("a", 100), strings.Repeat("€", 40), strings.Repeat("a€", 30) + "\xff"} {
		for n := 0; n <= len(s)+1; n++ {
			h, tl := truncateHead(s, n), truncateTail(s, n)
			if len(s) <= n {
				if h != s || tl != s {
					t.Fatalf("n=%d: %q shortened", n, s)
				}
				continue
			}
			if len(h) > n || len(tl) > n {
				t.Fatalf("n=%d: head %d tail %d bytes", n, len(h), len(tl))
			}
			if utf8.ValidString(s) && (!utf8.ValidString(h) || !utf8.ValidString(tl)) {
				t.Fatalf("n=%d: invalid UTF-8 %q %q", n, h, tl)
			}
			if n >= 30 && (!strings.HasSuffix(h, truncatedHead) || !strings.HasPrefix(tl, truncatedTail)) {
				t.Fatalf("n=%d: no marker: %q %q", n, h, tl)
			}
			if n >= 30 && (!strings.HasPrefix(s, strings.TrimSuffix(h, truncatedHead)) || !strings.HasSuffix(s, strings.TrimPrefix(tl, truncatedTail))) {
				t.Fatalf("n=%d: not a head/tail of the input: %q %q", n, h, tl)
			}
		}
	}
}

func TestListCheckRuns(t *testing.T) {
	mux := http.NewServeMux()
	var srvURL string
	mux.HandleFunc("GET /repos/o/r/commits/abc/check-runs", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("page") == "" {
			if q.Get("check_name") != "bvf boot" || q.Get("filter") != "all" || q.Get("per_page") != "100" {
				t.Errorf("query %q", r.URL.RawQuery)
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/commits/abc/check-runs?page=2>; rel="next"`, srvURL))
			fmt.Fprint(w, `{"total_count":2,"check_runs":[{"id":1,"name":"bvf boot","head_sha":"abc","status":"completed",
				"conclusion":"success","external_id":"run-1-1","started_at":"2026-12-02T10:00:00Z","completed_at":"2026-12-02T10:01:00Z",
				"html_url":"https://github.com/o/r/runs/1","details_url":"https://lab/1","app":{"id":777,"slug":"bvf-lab"},"output":{"title":"ok"}}]}`)
			return
		}
		fmt.Fprint(w, `{"total_count":2,"check_runs":[{"id":2,"name":"bvf boot","head_sha":"abc","status":"queued",
			"conclusion":null,"started_at":null,"completed_at":null,"app":{"id":777}}]}`)
	})
	c, srv := newTestClient(t, mux)
	srvURL = srv.URL
	runs, err := c.ListCheckRuns(context.Background(), "abc", "bvf boot")
	if err != nil {
		t.Fatal(err)
	}
	want := []CheckRunInfo{{
		ID: 1, Name: "bvf boot", HeadSHA: "abc", Status: "completed", Conclusion: "success", ExternalID: "run-1-1",
		StartedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), CompletedAt: time.Date(2026, 12, 2, 10, 1, 0, 0, time.UTC),
		AppID: 777, HTMLURL: "https://github.com/o/r/runs/1", DetailsURL: "https://lab/1",
	}, {
		ID: 2, Name: "bvf boot", HeadSHA: "abc", Status: "queued", AppID: 777,
	}}
	if !reflect.DeepEqual(runs, want) {
		t.Fatalf("check runs =\n%+v\nwant\n%+v", runs, want)
	}
}

func TestListCheckRunsAllNames(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/commits/abc/check-runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("check_name") {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
	})
	c, _ := newTestClient(t, mux)
	if _, err := c.ListCheckRuns(context.Background(), "abc", ""); err != nil {
		t.Fatal(err)
	}
}
