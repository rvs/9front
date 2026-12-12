package lab

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/console"
	"bvflab/internal/github"
	"bvflab/internal/githubtest"
	"bvflab/internal/kernelimg"
	"bvflab/internal/state"
)

func kernelBytes(t *testing.T) []byte {
	b, err := os.ReadFile("../kernelimg/testdata/9bvf10.head")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func artifactZip(t *testing.T, files map[string][]byte) []byte {
	z, err := githubtest.ArtifactZip("riscv64.tar.gz", files)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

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
}

func (g *fakeGH) err() error { return g.fail }

func (g *fakeGH) ListArtifacts(ctx context.Context, runID int64) ([]github.Artifact, error) {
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

type fakeBoard struct {
	report  board.Report
	err     error
	jobs    []board.Job
	healthy bool
	recover int
}

func (b *fakeBoard) Run(ctx context.Context, j board.Job) (board.Report, error) {
	b.jobs = append(b.jobs, j)
	if j.RawLog != nil {
		j.RawLog.Write([]byte("raw console\r\n"))
	}
	return b.report, b.err
}

func (b *fakeBoard) Recover(ctx context.Context) (bool, string) {
	b.recover++
	if b.healthy {
		return true, ""
	}
	return false, "no login"
}

func passReport() board.Report {
	return board.Report{
		Result:   console.Result{Verdict: console.Pass, Stage: console.StageKernel, Reason: `kernel printed "bootargs is"`},
		Lines:    []console.Line{{At: time.Second, Text: "U-Boot 2022.01"}, {At: 20 * time.Second, Text: "bootargs is (tcp, local!device)"}},
		Duration: 20 * time.Second,
		Healthy:  true,
	}
}

func setup(t *testing.T, kern []byte) (*Runner, *fakeGH, *fakeBoard, *state.State) {
	files := map[string][]byte{"riscv64/9rva23": []byte("other")}
	if kern != nil {
		files["riscv64/9bvf"] = kern
	}
	gh := &fakeGH{
		artifacts: []github.Artifact{
			{ID: 7, Name: "9front-amd64-abc"},
			{ID: 8, Name: "9front-riscv64-abc", SizeInBytes: 100},
		},
		zips: map[int64][]byte{8: artifactZip(t, files)},
	}
	b := &fakeBoard{report: passReport()}
	dir := t.TempDir()
	st, _ := state.Load(filepath.Join(dir, "state.json"))
	r := &Runner{
		GH: gh, Board: b, State: st,
		CheckName: "BeagleV-Fire", ArtifactPrefix: "9front-riscv64-", Tarball: "riscv64.tar.gz", Kernel: "riscv64/9bvf",
		Limits:  limitsForTest,
		WorkDir: dir, LogDir: filepath.Join(dir, "logs"), MaxTries: 2,
		Now: func() time.Time { return now },
	}
	return r, gh, b, st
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

func TestQueueCreatesAQueuedCheckRun(t *testing.T) {
	r, gh, _, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	c := gh.only(t)
	if j.CheckRunID == 0 || c.Status != "queued" || c.HeadSHA != "abc" || c.Name != "BeagleV-Fire" ||
		c.ExternalID != "run:1:1" || c.DetailsURL != j.RunURL {
		t.Fatalf("%+v %+v", j, c)
	}
}

func TestQueueSkipsACommitAlreadyReported(t *testing.T) {
	r, gh, _, _ := setup(t, kernelBytes(t))
	gh.existing = []github.CheckRunInfo{{ID: 50, HeadSHA: "abc", Name: "BeagleV-Fire", ExternalID: "run:1:1", Status: "completed", Conclusion: "success"}}
	j := queuedJob(t, r)
	if j.State != state.Skipped || len(gh.checks) != 0 {
		t.Fatalf("%+v, %d check runs", j, len(gh.checks))
	}
}

func TestPassingJob(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || !healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if len(b.jobs) != 1 || !bytes.Equal(b.jobs[0].Kernel, kernelBytes(t)) || b.jobs[0].Nonce == "" {
		t.Fatalf("board jobs %+v", b.jobs)
	}
	c := gh.only(t)
	if c.Status != "completed" || c.Conclusion != "success" || c.CompletedAt == nil || c.StartedAt == nil {
		t.Fatalf("%+v", c)
	}
	o := c.Output
	for _, want := range []string{"riscv64/9bvf", "9front-riscv64-abc", "sha256", "bootargs is"} {
		if !strings.Contains(o.Summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, o.Summary)
		}
	}
	if !strings.Contains(o.Text, "bootargs is (tcp, local!device)") || !strings.Contains(o.Title, "pass") && !strings.Contains(o.Title, "Booted") {
		t.Errorf("title %q text %q", o.Title, o.Text)
	}
	if j.State != state.Done || j.Verdict != "pass" || j.Finished.IsZero() {
		t.Errorf("%+v", j)
	}
	raw, err := os.ReadFile(filepath.Join(r.LogDir, "run-1-1.raw"))
	if err != nil || string(raw) != "raw console\r\n" {
		t.Errorf("raw log %q %v", raw, err)
	}
	if txt, _ := os.ReadFile(filepath.Join(r.LogDir, "run-1-1.txt")); !strings.Contains(string(txt), "bootargs is") {
		t.Errorf("text log %q", txt)
	}
	ents, _ := os.ReadDir(r.WorkDir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".zip") {
			t.Errorf("left %s", e.Name())
		}
	}
}

func TestFailingJob(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	b.report.Verdict, b.report.Reason = console.Fail, `kernel printed "panic: fault"`
	j := queuedJob(t, r)
	r.Execute(context.Background(), j)
	c := gh.only(t)
	if c.Conclusion != "failure" || !strings.Contains(c.Output.Title, "panic: fault") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
	if len(gh.comments) != 0 {
		t.Error("commented without comment_on_pr")
	}
}

// A run without the kernel is not the lab's business: no check run,
// no comment, nothing.
func TestNoArtifactOrKernelIsIgnored(t *testing.T) {
	for name, strip := range map[string]func(*fakeGH){
		"no kernel":   func(*fakeGH) {},
		"no artifact": func(gh *fakeGH) { gh.artifacts = gh.artifacts[:1] },
		"expired":     func(gh *fakeGH) { gh.artifacts[1].Expired = true },
	} {
		t.Run(name, func(t *testing.T) {
			kern := kernelBytes(t)
			if name == "no kernel" {
				kern = nil
			}
			r, gh, b, _ := setup(t, kern)
			strip(gh)
			j := queuedJob(t, r)
			if j.State != state.Skipped || j.CheckRunID != 0 || !strings.Contains(j.Reason, "riscv64") {
				t.Fatalf("%+v", j)
			}
			if len(gh.checks) != 0 || len(gh.comments) != 0 || len(gh.reactions) != 0 || len(b.jobs) != 0 {
				t.Fatalf("checks %v comments %q reactions %q boots %d", gh.checks, gh.comments, gh.reactions, len(b.jobs))
			}
		})
	}
}

func TestRetestWithoutKernelIsAnswered(t *testing.T) {
	r, gh, _, _ := setup(t, nil)
	j := &state.Job{Key: "run:1:1", RunID: 1, Attempt: 1, SHA: "abc", PR: 5, Comment: 100, State: state.Queued, Created: now}
	r.State.Put(j)
	if err := r.Queue(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(gh.checks) != 0 || j.State != state.Skipped {
		t.Fatalf("%+v %v", j, gh.checks)
	}
	if len(gh.comments) != 1 || !strings.Contains(gh.comments[0], "no riscv64/9bvf") || strings.Join(gh.reactions, " ") != "100:confused" {
		t.Fatalf("comments %q reactions %q", gh.comments, gh.reactions)
	}
}

func TestQueuedKernelIsNotDownloadedAgain(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if gh.downloads != 1 || len(b.jobs) != 1 || gh.only(t).Conclusion != "success" {
		t.Fatalf("%d downloads, %d boots", gh.downloads, len(b.jobs))
	}
	if ents, _ := filepath.Glob(filepath.Join(r.WorkDir, "kernel-*")); len(ents) != 0 {
		t.Fatalf("cache left: %v", ents)
	}
}

// The cache is only an optimisation: without it the kernel is
// downloaded again, and if it is gone by then the check is closed.
func TestKernelGoneBeforeBoot(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	os.Remove(r.cachePath(j))
	if _, err := r.Execute(context.Background(), j); err != nil || gh.downloads != 2 || len(b.jobs) != 1 {
		t.Fatalf("%v, %d downloads, %d boots", err, gh.downloads, len(b.jobs))
	}

	r, gh, b, _ = setup(t, kernelBytes(t))
	j = queuedJob(t, r)
	os.Remove(r.cachePath(j))
	gh.artifacts[1].Expired = true
	r.Execute(context.Background(), j)
	if c := gh.only(t); c.Conclusion != "skipped" || len(b.jobs) != 0 || j.State != state.Skipped {
		t.Fatalf("%+v, %d boots, %+v", c, len(b.jobs), j)
	}
}

// A build without the board's kernel is not a failure of the lab or of
// the kernel: the check run, already announced, ends neutral, not skipped.
func TestKernelMissingFromTheBuildEndsNeutral(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	os.Remove(r.cachePath(j))
	r.Kernel = "riscv64/9other"
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Title, "No riscv64/9other") ||
		len(b.jobs) != 0 || j.State != state.Done {
		t.Fatalf("%+v %+v, %d boots, %+v", c, c.Output, len(b.jobs), j)
	}
}

func TestSweepRemovesStaleKernels(t *testing.T) {
	r, _, _, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	stale := filepath.Join(r.WorkDir, "kernel-run-9-1")
	os.WriteFile(stale, []byte("x"), 0600)
	r.Sweep()
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale kernel kept")
	}
	if _, err := os.Stat(r.cachePath(j)); err != nil {
		t.Error("pending kernel removed")
	}
}

func TestNotABootableKernelFails(t *testing.T) {
	r, gh, b, _ := setup(t, []byte(strings.Repeat("x", 100)))
	j := queuedJob(t, r)
	r.Execute(context.Background(), j)
	if c := gh.only(t); c.Conclusion != "failure" || !strings.Contains(c.Output.Summary, "RISC-V image header") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
	if len(b.jobs) != 0 {
		t.Fatal("booted it")
	}
}

func TestInfraIsRetriedThenNeutral(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	b.report.Verdict, b.report.Reason = console.Infra, "U-Boot did not run this job's ci.scr"
	j := queuedJob(t, r)
	r.Execute(context.Background(), j)
	if j.State != state.Queued || j.Tries != 1 {
		t.Fatalf("after one try: %+v", j)
	}
	if c := gh.only(t); c.Status != "queued" {
		t.Fatalf("%+v", c)
	}
	r.Execute(context.Background(), j)
	if j.State != state.Done || j.Tries != 2 {
		t.Fatalf("after two: %+v", j)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Summary, "ci.scr") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
}

func TestBoardErrorIsInfra(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	b.report, b.err = board.Report{}, errors.New("board stage: no route to host")
	r.MaxTries = 1
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Summary, "no route to host") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
}

// The kernel booted; a failing plug on the way back to Linux says
// nothing against it.
func TestVerdictStandsWhenTheWayBackToLinuxFails(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	b.err = errors.New("power off: plug unreachable")
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if c := gh.only(t); c.Conclusion != "success" || !strings.Contains(c.Output.Summary, "plug unreachable") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
	if j.State != state.Done || len(b.jobs) != 1 {
		t.Errorf("%+v, %d boots", j, len(b.jobs))
	}
}

func TestUnhealthyAfterJob(t *testing.T) {
	r, _, b, _ := setup(t, kernelBytes(t))
	b.report.Healthy, b.report.Health = false, "no login"
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if j.State != state.Done {
		t.Errorf("the verdict stands: %+v", j)
	}
}

func TestGitHubErrorLeavesTheJobToResume(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	gh.fail = errors.New("502")
	_, err := r.Execute(context.Background(), j)
	if err == nil {
		t.Fatal("no error")
	}
	if !j.Pending() || len(b.jobs) != 0 {
		t.Fatalf("%+v, %d boots", j, len(b.jobs))
	}
}

func TestRetestRepliesOnThePR(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	b.report.Verdict, b.report.Reason = console.Fail, "panic"
	j := &state.Job{Key: "retest:100", RunID: 1, SHA: "abc", PR: 5, Comment: 100, State: state.Queued, Created: now}
	r.State.Put(j)
	if err := r.Queue(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if strings.Join(gh.reactions, " ") != "100:eyes" {
		t.Errorf("reactions %q", gh.reactions)
	}
	r.Execute(context.Background(), j)
	if len(gh.comments) != 1 || !strings.HasPrefix(gh.comments[0], "#5 ") || !strings.Contains(gh.comments[0], "fail") {
		t.Fatalf("comments %q", gh.comments)
	}
}

func TestCommentOnPRFailures(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	r.CommentOnPR = true
	b.report.Verdict, b.report.Reason = console.Fail, "panic"
	j := queuedJob(t, r)
	j.PR = 9
	r.Execute(context.Background(), j)
	if len(gh.comments) != 1 || !strings.HasPrefix(gh.comments[0], "#9 ") {
		t.Fatalf("comments %q", gh.comments)
	}
}

func TestAnswerRejectedRetest(t *testing.T) {
	r, gh, _, _ := setup(t, kernelBytes(t))
	j := &state.Job{Key: "retest:103", PR: 6, Comment: 103, State: state.Skipped, Reason: "no completed run"}
	if err := r.Answer(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(gh.comments) != 1 || !strings.Contains(gh.comments[0], "no completed run") || strings.Join(gh.reactions, " ") != "103:confused" {
		t.Fatalf("%q %q", gh.comments, gh.reactions)
	}
}

func TestSupersededCheckRunIsSkipped(t *testing.T) {
	r, gh, _, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	j.State, j.Reason = state.Superseded, "superseded by run:2:1"
	if err := r.Close(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if c := gh.only(t); c.Conclusion != "skipped" || !strings.Contains(c.Output.Summary, "run:2:1") {
		t.Fatalf("%+v", c)
	}
}

func TestConsoleTextKeepsTheTailWithinGitHubsLimit(t *testing.T) {
	var ls []console.Line
	for i := range 5000 {
		ls = append(ls, console.Line{At: time.Duration(i) * time.Millisecond, Text: fmt.Sprintf("line %d %s", i, strings.Repeat("x", 40))})
	}
	s := consoleText(ls)
	if len(s) > github.MaxOutputBytes || !strings.HasPrefix(s, "(") || !strings.Contains(s, "\n```\n") ||
		!strings.HasSuffix(s, "line 4999 "+strings.Repeat("x", 40)+"\n```\n") {
		t.Fatalf("%d bytes: %.200q ... %q", len(s), s, s[len(s)-80:])
	}
}

func TestConsoleTextCannotEndTheCodeBlock(t *testing.T) {
	s := consoleText([]console.Line{{At: time.Second, Text: "a ``` b"}})
	if strings.Count(s, "```") != 2 {
		t.Fatalf("%q", s)
	}
}

func TestCommentOnPRIsOnlyForFailures(t *testing.T) {
	r, gh, _, _ := setup(t, kernelBytes(t))
	r.CommentOnPR = true
	j := queuedJob(t, r)
	j.PR = 9
	r.Execute(context.Background(), j)
	if len(gh.comments) != 0 {
		t.Fatalf("comments %q", gh.comments)
	}
}

var limitsForTest = kernelimg.Limits{MaxZip: 1 << 20, MaxTarball: 1 << 20, MaxKernel: 1 << 20, MaxEntries: 100}

func TestUserlandJobSendsTheTarballAndCommit(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	r.Userland = true
	b.report.Stage = console.StageTests
	j := queuedJob(t, r)
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(b.jobs) != 1 {
		t.Fatalf("%d boots", len(b.jobs))
	}
	bj := b.jobs[0]
	zr, err := zip.NewReader(bytes.NewReader(gh.zips[8]), int64(len(gh.zips[8])))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("riscv64.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	tarball, _ := io.ReadAll(f)
	if bj.SHA != "abc" || !bytes.Equal(bj.Userland, tarball) || !bytes.Equal(bj.Kernel, kernelBytes(t)) {
		t.Fatalf("sha %q, %d userland bytes", bj.SHA, len(bj.Userland))
	}
	if gh.downloads != 1 {
		t.Errorf("%d downloads", gh.downloads)
	}
	if c := gh.only(t); c.Conclusion != "success" || !strings.Contains(c.Output.Title, "userland tests") {
		t.Errorf("%+v %+v", c, c.Output)
	}
	if ents, _ := filepath.Glob(filepath.Join(r.WorkDir, "userland-*")); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

// A kernel cached before userland tests were turned on is fetched
// again for its tarball.
func TestUserlandWithoutACachedTarballDownloadsAgain(t *testing.T) {
	r, gh, b, _ := setup(t, kernelBytes(t))
	j := queuedJob(t, r)
	r.Userland = true
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if gh.downloads != 2 || len(b.jobs) != 1 || len(b.jobs[0].Userland) == 0 {
		t.Fatalf("%d downloads, %d boots", gh.downloads, len(b.jobs))
	}
}
