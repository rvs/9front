package controller

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"bvflab/internal/executor"
	"bvflab/internal/executor/executortest"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

// The lifecycle of the controller is told by scenarios, each a short
// story run against a fake GitHub and a fake executor, whose traces are
// kept in testdata/lifecycle.txt and shown in nix/LIFECYCLE.md.  When a
// change of the controller changes a trace, the test fails with the
// difference; if it is meant, -update rewrites both.
var update = flag.Bool("update", false, "rewrite testdata/lifecycle.txt and the traces in nix/LIFECYCLE.md")

const doc = "../../../LIFECYCLE.md"

// A world is a controller, with a fake GitHub and a fake executor that
// pass what they are given, and the trace of what it does.
type world struct {
	t      *testing.T
	gh     *fakeGH
	x      *executortest.Fake
	r      *Runner
	s      *Service
	tr     *trace
	clock  time.Time
	cancel context.CancelFunc
}

func newWorld(t *testing.T) *world {
	r, gh, x, _ := setup(t)
	w := &world{t: t, gh: gh, x: x, r: r, tr: &trace{}, clock: now}
	x.Report = passing()
	r.Log = slog.New(w.tr)
	r.GH = tracedGH{gh, w.tr}
	r.Exec = tracedExec{x, w.tr}
	r.Now = func() time.Time { return w.clock }
	w.service()
	return w
}

func (w *world) service() {
	w.s = &Service{GH: tracedGH{w.gh, w.tr}, Runner: w.r, Policy: policy(), Workflow: "kernel.yml",
		Interval: time.Minute, BrokenDelay: 10 * time.Minute, Keep: 30 * 24 * time.Hour}
}

// build is the artifact that GitHub has for a run.
func (w *world) build(run int64, sha string) {
	if w.gh.byRun == nil {
		w.gh.byRun = map[int64][]github.Artifact{}
	}
	w.gh.byRun[run] = []github.Artifact{{ID: 100 + run, Name: "9front-riscv64-" + sha}}
	w.gh.zips[100+run] = []byte(zipBytes)
}

func (w *world) poll() {
	w.tr.add("# poll")
	if err := w.s.Poll(context.Background()); err != nil {
		w.tr.add("poll -> error: %v", err)
	}
}

func (w *world) step() {
	w.tr.add("# step")
	if _, err := w.s.Step(context.Background()); err != nil {
		w.tr.add("step -> error: %v", err)
	}
}

func (w *world) later(d time.Duration) {
	w.clock = w.clock.Add(d)
	w.tr.add("# %v later", d)
}

// forget drops the trace so far, which was only to set the scene.
func (w *world) forget() { w.tr.clear() }

// run is the service in its loop, as the program runs it, until it
// has slept as many times as there are hooks, each run after one
// sleep, and one more.
func (w *world) run(hooks ...func()) {
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	defer cancel()
	n := 0
	w.s.Sleep = func(ctx context.Context, d time.Duration) error {
		w.tr.add("sleep %v", d)
		if n < len(hooks) {
			hooks[n]()
			n++
			return nil
		}
		cancel()
		return ctx.Err()
	}
	w.s.Run(ctx)
}

// restart is the program starting again: a new service, with the state
// read from its file.
func (w *world) restart() {
	w.tr.add("# restart")
	st, err := state.Load(filepath.Join(filepath.Dir(w.r.WorkDir), "state.json"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.r.State = st
	w.service()
}

func (w *world) pushRun(id int64, sha, branch string) {
	w.build(id, sha)
	w.gh.runs = append(w.gh.runs, push(id, sha, branch, time.Hour))
}

func (w *world) prRun(id int64, sha string, num int) {
	w.build(id, sha)
	w.gh.runs = append(w.gh.runs, pr(id, sha, num, false, time.Hour))
	w.gh.prs = append(w.gh.prs, github.PullRequest{Number: num, HeadSHA: sha})
}

var scenarios = []struct {
	name string
	run  func(w *world)
}{
	{"pass", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.poll()
		w.step()
	}},
	{"fail", func(w *world) {
		w.r.CommentOnPR = true
		w.prRun(1, "abc", 5)
		w.x.Report = executor.Report{Verdict: executor.Fail, Reason: `kernel printed "panic: fault"`, Stage: "kernel",
			Duration: 12 * time.Second, Healthy: true}
		w.poll()
		w.step()
	}},
	{"retest", func(w *world) {
		w.prRun(1, "abc", 5)
		w.poll()
		w.step()
		w.forget()
		w.gh.issueCmts = []github.Comment{comment(100, 5, "/bvf-lab retest", "MEMBER")}
		w.poll()
		w.step()
	}},
	{"retest-refused", func(w *world) {
		w.gh.issueCmts = []github.Comment{
			comment(100, 77, "/bvf-lab retest", "MEMBER"),
			comment(101, 77, "/bvf-lab retest", "NONE"),
		}
		w.poll()
		w.poll()
	}},
	{"reaction-fails", func(w *world) {
		w.prRun(1, "abc", 5)
		w.poll()
		w.step()
		w.forget()
		w.gh.failReaction = errors.New("403 Forbidden")
		w.gh.issueCmts = []github.Comment{comment(100, 5, "/bvf-lab retest", "MEMBER")}
		w.poll()
		w.step()
	}},
	{"nothing-to-test", func(w *world) {
		w.x.InspectErr = nothingToTest()
		w.prRun(1, "abc", 5)
		w.poll()
		w.step()
		w.gh.issueCmts = []github.Comment{comment(100, 5, "/bvf-lab retest", "OWNER")}
		w.poll()
	}},
	{"no-build", func(w *world) {
		w.gh.byRun = map[int64][]github.Artifact{1: nil}
		w.gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
		w.poll()
	}},
	{"superseded", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.poll()
		w.forget()
		w.pushRun(2, "def", "main")
		w.poll()
		w.step()
	}},
	{"known", func(w *world) {
		w.gh.existing = []github.CheckRunInfo{{ID: 50, HeadSHA: "abc", Name: "BeagleV-Fire", ExternalID: "run:1:1", Status: "completed", Conclusion: "success"}}
		w.pushRun(1, "abc", "main")
		w.poll()
		w.step()
	}},
	{"lab-failure", func(w *world) {
		w.x.Report = executor.Report{Verdict: executor.Infra, Reason: "U-Boot did not run this job's ci.scr", Healthy: true}
		w.pushRun(1, "abc", "main")
		w.poll()
		w.step()
		w.x.Report = passing()
		w.step()
	}},
	{"unusable", func(w *world) {
		w.x.InspectErr = unusableKernel()
		w.pushRun(1, "abc", "main")
		w.poll()
		w.step()
	}},
	{"test-bed-down", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.gh.runs = append(w.gh.runs, push(2, "def", "dev", 30*time.Minute))
		w.build(2, "def")
		rep := passing()
		rep.Healthy, rep.Health = false, "no login"
		w.x.Report = rep
		w.x.Down, w.x.Why = true, "no login"
		w.poll()
		w.step()
		w.step()
		w.later(5 * time.Minute)
		w.step()
		w.later(6 * time.Minute)
		w.x.Down, w.x.Report = false, passing()
		w.step()
	}},
	{"restart", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.x.RunErr = context.Canceled
		w.x.OnRun = func(context.Context, executor.Request) { w.cancel() }
		w.run()
		w.restart()
		w.x.RunErr, w.x.OnRun = nil, nil
		w.run()
	}},
	{"interrupted", func(w *world) {
		w.r.State.Put(&state.Job{Key: "run:1:1", RunID: 1, Attempt: 1, SHA: "abc", Branch: "main", Event: "push",
			RunURL: "https://github.com/run/abc", Group: "push:aifoundry-org/9front:main", Created: now,
			State: state.Running, Tries: 2, CheckRunID: 1, Started: now})
		w.r.State.Save()
		w.gh.checks = map[int64]github.CheckRun{1: {Name: "BeagleV-Fire", HeadSHA: "abc", Status: "in_progress", ExternalID: "run:1:1"}}
		w.gh.nextID = 1
		w.restart()
		w.run()
	}},
	{"github-down", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.gh.fail = &github.APIError{Method: "GET", Path: "/actions/runs", StatusCode: 403, RateLimited: true, RetryAfter: 7 * time.Minute}
		w.run(func() { w.gh.fail = nil })
	}},
	{"github-fails-at-start", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.poll()
		w.forget()
		w.gh.fail = errBadGateway
		w.run(func() { w.gh.fail = nil })
	}},
	{"unreported", func(w *world) {
		w.pushRun(1, "abc", "main")
		w.x.OnRun = func(context.Context, executor.Request) { w.gh.fail = errBadGateway }
		w.poll()
		w.step()
	}},
}

// traces runs the scenarios and returns what each did.
func traces(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			w := newWorld(t)
			sc.run(w)
			out[sc.name] = w.tr.text()
		})
	}
	return out
}

func golden(got map[string]string) string {
	var b strings.Builder
	for _, sc := range scenarios {
		fmt.Fprintf(&b, "== %s\n%s\n", sc.name, got[sc.name])
	}
	return b.String()
}

// diff says where two texts differ, with a few lines around.
func diff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	i := 0
	for i < len(w) && i < len(g) && w[i] == g[i] {
		i++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "first difference at line %d:\n", i+1)
	for k := max(0, i-3); k < min(max(len(w), len(g)), i+4); k++ {
		if k < len(w) && k < len(g) && w[k] == g[k] {
			fmt.Fprintf(&b, "  %s\n", w[k])
			continue
		}
		if k < len(w) {
			fmt.Fprintf(&b, "- %s\n", w[k])
		}
		if k < len(g) {
			fmt.Fprintf(&b, "+ %s\n", g[k])
		}
	}
	return b.String()
}

func TestLifecycleTraces(t *testing.T) {
	got := golden(traces(t))
	file := filepath.Join("testdata", "lifecycle.txt")
	if *update {
		if err := os.MkdirAll("testdata", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Fatalf("the controller does something else than before (go test -update, if meant):\n%s", diff(string(want), got))
	}
}

// block finds the trace of a scenario in the document, between the
// line that opens it and the one that ends it.
func block(text, name string) (start, end int, ok bool) {
	open := "<!-- trace: " + name + " -->\n```text\n"
	start = strings.Index(text, open)
	if start < 0 {
		return 0, 0, false
	}
	start += len(open)
	end = strings.Index(text[start:], "```\n<!-- end -->")
	if end < 0 {
		return 0, 0, false
	}
	return start, start + end, true
}

// The document shows the traces, and cannot say something else than
// what the controller does.
func TestLifecycleDocShowsTheTraces(t *testing.T) {
	got := traces(t)
	b, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, sc := range scenarios {
		start, end, ok := block(text, sc.name)
		if !ok {
			t.Errorf("%s has no block for the scenario %s: <!-- trace: %s -->, a text fence, <!-- end -->", doc, sc.name, sc.name)
			continue
		}
		if *update {
			text = text[:start] + got[sc.name] + text[end:]
		} else if text[start:end] != got[sc.name] {
			t.Errorf("%s shows another trace of %s (go test -update, if the change is meant):\n%s", doc, sc.name, diff(text[start:end], got[sc.name]))
		}
	}
	if *update {
		if err := os.WriteFile(doc, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// An eventDoc is a row of the table of events in the document.
type eventDoc struct {
	name, level string
	attrs       []string // after job and state, in the order logged
	state       string   // of the job after the event: a state, or words, or empty for none
}

// docEvents reads the table of events.
func docEvents(t *testing.T) []eventDoc {
	t.Helper()
	b, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	i, j := strings.Index(text, "<!-- events -->"), strings.Index(text, "<!-- end events -->")
	if i < 0 || j < i {
		t.Fatalf("%s has no table of events between <!-- events --> and <!-- end events -->", doc)
	}
	var out []eventDoc
	for _, row := range strings.Split(text[i:j], "\n") {
		if !strings.HasPrefix(row, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(row, "| "), "|")
		if len(cells) != 6 {
			t.Fatalf("%s: a row of the table of events has %d cells, not 6: %s", doc, len(cells), row)
		}
		for k := range cells {
			cells[k] = strings.TrimSpace(cells[k])
		}
		d := eventDoc{name: strings.Trim(cells[0], "`"), level: cells[1], state: cells[4]}
		for _, a := range strings.Split(cells[3], ",") {
			if a = strings.TrimSpace(a); a != "" {
				d.attrs = append(d.attrs, strings.Fields(a)[0])
			}
		}
		out = append(out, d)
	}
	return out
}

// Every event is in the document, with a row of its own in the table
// of events, in the order of Events(), at the level that it is logged.
func TestLifecycleDocHasEveryEvent(t *testing.T) {
	var have, want []string
	rows := docEvents(t)
	for _, d := range rows {
		have = append(have, d.name)
	}
	for _, e := range Events() {
		want = append(want, string(e))
	}
	for _, e := range want {
		if !slices.Contains(have, e) {
			t.Errorf("%s has no row for the event %q", doc, e)
		}
	}
	for _, e := range have {
		if !slices.Contains(want, e) {
			t.Errorf("%s has a row for %q, which is no event", doc, e)
		}
	}
	if !slices.Equal(have, want) {
		t.Errorf("the table of events is not in the order of Events():\n got %v\nwant %v", have, want)
	}
	for _, d := range rows {
		for _, e := range Events() {
			if string(e) == d.name && d.level != strings.ToLower(e.level().String()) {
				t.Errorf("%s says %q is logged at %q, it is logged at %v", doc, d.name, d.level, e.level())
			}
		}
	}
}

var attrRe = regexp.MustCompile(`(\w+)=("(?:[^"\\]|\\.)*"|\S+)`)

// What the table says of an event is what the traces show of it: the
// attributes, in order, and the state of the job after it.
func TestLifecycleDocDescribesTheEvents(t *testing.T) {
	all := golden(traces(t))
	states := []string{"queued", "running", "done", "skipped", "superseded"}
	for _, d := range docEvents(t) {
		line := regexp.MustCompile("(?m)^event (?:warn |error )?" + d.name + "(?: .*)?$")
		seen := line.FindAllString(all, -1)
		if len(seen) == 0 {
			continue // TestEveryEventIsInATrace
		}
		for _, l := range seen {
			var keys []string
			vals := map[string]string{}
			for _, m := range attrRe.FindAllStringSubmatch(l, -1) {
				keys = append(keys, m[1])
				vals[m[1]] = m[2]
			}
			job := d.state != ""
			if job != (len(keys) >= 2 && keys[0] == "job" && keys[1] == "state") {
				t.Errorf("%s: %q is said to %s a job, and %s: %s", doc, d.name, map[bool]string{true: "concern", false: "not concern"}[job],
					map[bool]string{true: "the trace does not show one", false: "the trace shows one"}[job], l)
				continue
			}
			if job {
				keys = keys[2:]
				if slices.Contains(states, d.state) && vals["state"] != d.state {
					t.Errorf("%s says the job is %s after %q: %s", doc, d.state, d.name, l)
				}
			}
			if !slices.Equal(keys, d.attrs) {
				t.Errorf("%s says %q has the attributes %v, the trace has %v: %s", doc, d.name, d.attrs, keys, l)
			}
		}
	}
}

// Every event happens in some scenario, so that the document shows it.
func TestEveryEventIsInATrace(t *testing.T) {
	all := golden(traces(t))
	for _, e := range Events() {
		if !regexp.MustCompile("(?m)^event (warn |error )?" + string(e) + "( |$)").MatchString(all) {
			t.Errorf("no scenario has the event %q", e)
		}
	}
}
