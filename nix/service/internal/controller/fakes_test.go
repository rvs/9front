package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/executor"
	"bvflab/internal/executor/executortest"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

// zipBytes is what the fake GitHub serves as the artifact of a run: the
// controller does not read it, only the executor does.
const zipBytes = "the artifact zip"

type fakeGH struct {
	mu        sync.Mutex
	artifacts []github.Artifact
	zips      map[int64][]byte
	checks    map[int64]github.CheckRun // by id, merged updates
	existing  []github.CheckRunInfo
	comments  []string
	reactions []string
	nextID    int64
	fail      error // returned by every call when set
	runs      []github.Run
	prs       []github.PullRequest
	issueCmts []github.Comment
	listed    int
	downloads int

	byRun        map[int64][]github.Artifact // the artifacts of a run, if set; else artifacts
	failReaction error                       // returned by AddReaction when set
}

func (g *fakeGH) err() error { return g.fail }

func (g *fakeGH) ListArtifacts(ctx context.Context, runID int64) ([]github.Artifact, error) {
	if a, ok := g.byRun[runID]; ok {
		return a, g.err()
	}
	return g.artifacts, g.err()
}

func (g *fakeGH) DownloadArtifact(ctx context.Context, id int64, w io.Writer, max int64) (int64, error) {
	if g.fail != nil {
		return 0, g.fail
	}
	g.downloads++
	z, ok := g.zips[id]
	if !ok {
		return 0, errors.New("404")
	}
	if int64(len(z)) > max {
		return 0, errors.New("too big")
	}
	n, err := w.Write(z)
	return int64(n), err
}

func (g *fakeGH) CreateCheckRun(ctx context.Context, c github.CheckRun) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fail != nil {
		return 0, g.fail
	}
	if g.checks == nil {
		g.checks = map[int64]github.CheckRun{}
	}
	g.nextID++
	g.checks[g.nextID] = c
	return g.nextID, nil
}

func (g *fakeGH) UpdateCheckRun(ctx context.Context, id int64, c github.CheckRun) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fail != nil {
		return g.fail
	}
	old, ok := g.checks[id]
	if !ok {
		return fmt.Errorf("no check run %d", id)
	}
	c.HeadSHA, c.Name = old.HeadSHA, old.Name
	if c.StartedAt == nil {
		c.StartedAt = old.StartedAt
	}
	if c.ExternalID == "" {
		c.ExternalID = old.ExternalID
	}
	g.checks[id] = c
	return nil
}

func (g *fakeGH) ListCheckRuns(ctx context.Context, sha, name string) ([]github.CheckRunInfo, error) {
	var out []github.CheckRunInfo
	for _, c := range g.existing {
		if c.HeadSHA == sha && c.Name == name {
			out = append(out, c)
		}
	}
	return out, g.err()
}

func (g *fakeGH) CreateIssueComment(ctx context.Context, issue int, body string) (int64, error) {
	g.comments = append(g.comments, fmt.Sprintf("#%d %s", issue, body))
	return 1, g.err()
}

func (g *fakeGH) AddReaction(ctx context.Context, id int64, content string) error {
	if g.failReaction != nil {
		return g.failReaction
	}
	g.reactions = append(g.reactions, fmt.Sprintf("%d:%s", id, content))
	return g.err()
}

func (g *fakeGH) ListRuns(ctx context.Context, wf string, f github.RunFilter) ([]github.Run, error) {
	g.listed++
	return g.runs, g.err()
}

func (g *fakeGH) ListOpenPRs(ctx context.Context) ([]github.PullRequest, error) {
	return g.prs, g.err()
}

func (g *fakeGH) ListIssueComments(ctx context.Context, since time.Time) ([]github.Comment, error) {
	return g.issueCmts, g.err()
}

func (g *fakeGH) only(t *testing.T) github.CheckRun {
	t.Helper()
	if len(g.checks) != 1 {
		t.Fatalf("%d check runs", len(g.checks))
	}
	for _, c := range g.checks {
		return c
	}
	panic("unreachable")
}

// A recorder is a slog handler that keeps the events logged, each as
// "level name key=value ...".
type recorder struct {
	mu    sync.Mutex
	lines []string
}

func (h *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *recorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *recorder) WithGroup(string) slog.Handler            { return h }

func (h *recorder) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", strings.ToLower(r.Level.String()), r.Message)
	r.Attrs(func(a slog.Attr) bool {
		v := a.Value.String()
		if strings.ContainsAny(v, " \t\n\"") {
			v = fmt.Sprintf("%q", v)
		}
		fmt.Fprintf(&b, " %s=%s", a.Key, v)
		return true
	})
	h.mu.Lock()
	h.lines = append(h.lines, b.String())
	h.mu.Unlock()
	return nil
}

// names are the events so far, without level or attributes.
func (h *recorder) names() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ns []string
	for _, l := range h.lines {
		f := strings.Fields(l)
		ns = append(ns, f[1])
	}
	return strings.Join(ns, " ")
}

// find is the first event line that starts with name and has all of
// the attributes, or "".
func (h *recorder) find(name string, attrs ...string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
next:
	for _, l := range h.lines {
		if f := strings.Fields(l); len(f) < 2 || f[1] != name {
			continue
		}
		for _, a := range attrs {
			if !strings.Contains(l, " "+a) {
				continue next
			}
		}
		return l
	}
	return ""
}

func (h *recorder) clear() {
	h.mu.Lock()
	h.lines = nil
	h.mu.Unlock()
}

// setup is a runner with a fake GitHub that has an artifact for the
// commit abc, and a fake executor that passes it.  The recorder has
// its events.
func setup(t *testing.T) (*Runner, *fakeGH, *executortest.Fake, *recorder) {
	gh := &fakeGH{
		artifacts: []github.Artifact{
			{ID: 7, Name: "9front-amd64-abc"},
			{ID: 8, Name: "9front-riscv64-abc", SizeInBytes: 100},
		},
		zips: map[int64][]byte{8: []byte(zipBytes)},
	}
	x := &executortest.Fake{Facts: []executor.Fact{{Name: "kernel", Value: "riscv64/9bvf"}, {Name: "sha256", Value: "5ee1"}, {Name: "size", Value: "1234 bytes"}}}
	dir := t.TempDir()
	st, _ := state.Load(filepath.Join(dir, "state.json"))
	rec := &recorder{}
	r := &Runner{
		GH: gh, Exec: x, State: st,
		CheckName: "BeagleV-Fire", ArtifactPrefix: "9front-riscv64-", MaxArtifact: 1 << 20,
		WorkDir: filepath.Join(dir, "tmp"), MaxTries: 2,
		Now: func() time.Time { return now },
		Log: slog.New(rec),
	}
	return r, gh, x, rec
}

func queuedJob(t *testing.T, r *Runner) *state.Job {
	j := &state.Job{Key: "run:1:1", RunID: 1, Attempt: 1, SHA: "abc", Branch: "main", Event: "push",
		RunURL: "https://github.com/x/runs/1", State: state.Queued, Created: now}
	r.State.Put(j)
	if err := r.Queue(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	return j
}
