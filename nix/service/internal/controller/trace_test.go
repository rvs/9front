package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"bvflab/internal/executor"
	"bvflab/internal/github"
)

// A trace is the record of what the controller does in a scenario, in
// order: the calls it makes to GitHub ("gh") and to the executor
// ("exec"), and the events it logs ("event"), which it has as a slog
// handler.  Nothing in it depends on the time of the day, so that it can
// be compared with what was recorded before.
type trace struct {
	mu    sync.Mutex
	lines []string
}

func (tr *trace) add(format string, args ...any) {
	tr.mu.Lock()
	tr.lines = append(tr.lines, fmt.Sprintf(format, args...))
	tr.mu.Unlock()
}

func (tr *trace) text() string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.lines) == 0 {
		return ""
	}
	return strings.Join(tr.lines, "\n") + "\n"
}

func (tr *trace) clear() {
	tr.mu.Lock()
	tr.lines = nil
	tr.mu.Unlock()
}

func (tr *trace) Enabled(context.Context, slog.Level) bool { return true }
func (tr *trace) WithAttrs([]slog.Attr) slog.Handler       { return tr }
func (tr *trace) WithGroup(string) slog.Handler            { return tr }

func (tr *trace) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString("event ")
	if r.Level > slog.LevelInfo {
		b.WriteString(strings.ToLower(r.Level.String()) + " ")
	}
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		v := a.Value.String()
		if v == "" || strings.ContainsAny(v, " \t\n\"") {
			v = fmt.Sprintf("%q", v)
		}
		fmt.Fprintf(&b, " %s=%s", a.Key, v)
		return true
	})
	tr.add("%s", b.String())
	return nil
}

// A tracedGH is the fake GitHub, traced.
type tracedGH struct {
	*fakeGH
	tr *trace
}

func outcomeOf(err error) string {
	if err != nil {
		return " -> error: " + err.Error()
	}
	return ""
}

func (g tracedGH) ListRuns(ctx context.Context, wf string, f github.RunFilter) ([]github.Run, error) {
	runs, err := g.fakeGH.ListRuns(ctx, wf, f)
	g.tr.add("gh ListRuns workflow=%s%s", wf, outcomeOf(err))
	return runs, err
}

func (g tracedGH) ListOpenPRs(ctx context.Context) ([]github.PullRequest, error) {
	prs, err := g.fakeGH.ListOpenPRs(ctx)
	g.tr.add("gh ListOpenPRs%s", outcomeOf(err))
	return prs, err
}

func (g tracedGH) ListIssueComments(ctx context.Context, since time.Time) ([]github.Comment, error) {
	cs, err := g.fakeGH.ListIssueComments(ctx, since)
	g.tr.add("gh ListIssueComments%s", outcomeOf(err))
	return cs, err
}

func (g tracedGH) ListCheckRuns(ctx context.Context, sha, name string) ([]github.CheckRunInfo, error) {
	cs, err := g.fakeGH.ListCheckRuns(ctx, sha, name)
	g.tr.add("gh ListCheckRuns sha=%s%s", sha, outcomeOf(err))
	return cs, err
}

func (g tracedGH) ListArtifacts(ctx context.Context, runID int64) ([]github.Artifact, error) {
	as, err := g.fakeGH.ListArtifacts(ctx, runID)
	g.tr.add("gh ListArtifacts run=%d%s", runID, outcomeOf(err))
	return as, err
}

func (g tracedGH) DownloadArtifact(ctx context.Context, id int64, w io.Writer, max int64) (int64, error) {
	n, err := g.fakeGH.DownloadArtifact(ctx, id, w, max)
	g.tr.add("gh DownloadArtifact artifact=%d%s", id, outcomeOf(err))
	return n, err
}

func checkLine(c github.CheckRun) string {
	s := " status=" + c.Status
	if c.Conclusion != "" {
		s += " conclusion=" + c.Conclusion
	}
	if c.Output != nil {
		s += fmt.Sprintf(" title=%q", c.Output.Title)
	}
	return s
}

func (g tracedGH) CreateCheckRun(ctx context.Context, c github.CheckRun) (int64, error) {
	id, err := g.fakeGH.CreateCheckRun(ctx, c)
	if err != nil {
		g.tr.add("gh CreateCheckRun external_id=%s%s%s", c.ExternalID, checkLine(c), outcomeOf(err))
	} else {
		g.tr.add("gh CreateCheckRun external_id=%s%s -> check_run=%d", c.ExternalID, checkLine(c), id)
	}
	return id, err
}

func (g tracedGH) UpdateCheckRun(ctx context.Context, id int64, c github.CheckRun) error {
	err := g.fakeGH.UpdateCheckRun(ctx, id, c)
	g.tr.add("gh UpdateCheckRun check_run=%d%s%s", id, checkLine(c), outcomeOf(err))
	return err
}

func (g tracedGH) CreateIssueComment(ctx context.Context, issue int, body string) (int64, error) {
	id, err := g.fakeGH.CreateIssueComment(ctx, issue, body)
	g.tr.add("gh CreateIssueComment issue=%d body=%q%s", issue, body, outcomeOf(err))
	return id, err
}

func (g tracedGH) AddReaction(ctx context.Context, id int64, content string) error {
	err := g.fakeGH.AddReaction(ctx, id, content)
	g.tr.add("gh AddReaction comment=%d content=%s%s", id, content, outcomeOf(err))
	return err
}

// A tracedExec is an executor, traced.
type tracedExec struct {
	executor.Executor
	tr *trace
}

func (e tracedExec) Inspect(ctx context.Context, a executor.Artifact) (executor.Subject, error) {
	s, err := e.Executor.Inspect(ctx, a)
	res := " -> ok"
	if ref := executor.Refused(err); ref != nil {
		res = fmt.Sprintf(" -> refused kind=%s", map[executor.RefusalKind]string{executor.NothingToTest: "nothing-to-test", executor.Unusable: "unusable"}[ref.Kind])
	} else if err != nil {
		res = outcomeOf(err)
	}
	e.tr.add("exec Inspect artifact=%s%s", a.Name, res)
	return s, err
}

func (e tracedExec) Run(ctx context.Context, r executor.Request) (executor.Report, error) {
	rep, err := e.Executor.Run(ctx, r)
	res := fmt.Sprintf(" -> verdict=%s healthy=%v", rep.Verdict, rep.Healthy)
	if err != nil {
		res = outcomeOf(err)
	}
	e.tr.add("exec Run job=%s artifact=%s%s", r.Job, r.Artifact.Name, res)
	return rep, err
}

func (e tracedExec) Recover(ctx context.Context) (bool, string) {
	ok, why := e.Executor.Recover(ctx)
	if ok {
		e.tr.add("exec Recover -> ok")
	} else {
		e.tr.add("exec Recover -> down: %s", why)
	}
	return ok, why
}

var errBadGateway = errors.New("502 Bad Gateway")
