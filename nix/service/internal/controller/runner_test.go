package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/executor"
	"bvflab/internal/executor/executortest"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

func nothingToTest() error {
	return &executor.Refusal{Kind: executor.NothingToTest, Title: "No riscv64/9bvf in the build",
		Detail: "9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz"}
}

func unusableKernel() error {
	return &executor.Refusal{Kind: executor.Unusable, Title: "Kernel unusable",
		Detail: "riscv64/9bvf from 9front-riscv64-abc: not a RISC-V image header"}
}

func passing() executor.Report {
	rep := executortest.PassReport()
	rep.Title = "Booted in 20s"
	return rep
}

func TestQueueCreatesAQueuedCheckRun(t *testing.T) {
	r, gh, x, rec := setup(t)
	j := queuedJob(t, r)
	c := gh.only(t)
	if j.CheckRunID == 0 || c.Status != "queued" || c.HeadSHA != "abc" || c.Name != "BeagleV-Fire" ||
		c.ExternalID != "run:1:1" || c.DetailsURL != j.RunURL || c.Output.Title != "Waiting for the BeagleV-Fire" {
		t.Fatalf("%+v %+v", j, c)
	}
	if len(x.Inspected) != 1 || x.Inspected[0].Artifact.Name != "9front-riscv64-abc" || string(x.Inspected[0].Data) != zipBytes || len(x.Runs) != 0 {
		t.Fatalf("the executor saw %+v, ran %d", x.Inspected, len(x.Runs))
	}
	if _, err := os.Stat(r.artifactPath(j)); err != nil || j.Artifact != "9front-riscv64-abc" {
		t.Errorf("the artifact is not kept for the job: %v, %q", err, j.Artifact)
	}
	if rec.names() != "announced" {
		t.Errorf("events %s", rec.names())
	}
}

func TestQueueSkipsACommitAlreadyReported(t *testing.T) {
	r, gh, x, rec := setup(t)
	gh.existing = []github.CheckRunInfo{{ID: 50, HeadSHA: "abc", Name: "BeagleV-Fire", ExternalID: "run:1:1", Status: "completed", Conclusion: "success"}}
	j := queuedJob(t, r)
	if j.State != state.Skipped || j.CheckRunID != 50 || len(gh.checks) != 0 || gh.downloads != 0 || len(x.Inspected) != 0 {
		t.Fatalf("%+v, %d check runs, %d downloads", j, len(gh.checks), gh.downloads)
	}
	if rec.names() != "known" {
		t.Errorf("events %s", rec.names())
	}
}

func TestPassingJob(t *testing.T) {
	r, gh, x, rec := setup(t)
	x.Report = passing()
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || !healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if len(x.Runs) != 1 || x.Runs[0].Job != "run:1:1" || x.Runs[0].Artifact.Name != "9front-riscv64-abc" || string(x.Runs[0].Data) != zipBytes {
		t.Fatalf("runs %+v", x.Runs)
	}
	if len(x.Inspected) != 2 {
		t.Errorf("%d inspections: one to announce, one to test", len(x.Inspected))
	}
	c := gh.only(t)
	if c.Status != "completed" || c.Conclusion != "success" || c.CompletedAt == nil || c.StartedAt == nil {
		t.Fatalf("%+v", c)
	}
	o := c.Output
	for _, want := range []string{"**pass** at stage *kernel* after 20.0s", "| artifact | `9front-riscv64-abc` |", "| kernel | `riscv64/9bvf` |",
		"| sha256 | `5ee1` |", "| size | `1234 bytes` |", "| run | https://github.com/x/runs/1 |", `bootargs is`} {
		if !strings.Contains(o.Summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, o.Summary)
		}
	}
	if !strings.Contains(o.Text, "bootargs is (tcp, local!device)") || o.Title != "Booted in 20s" {
		t.Errorf("title %q text %q", o.Title, o.Text)
	}
	if j.State != state.Done || j.Verdict != "pass" || j.Finished.IsZero() || j.Artifact != "" {
		t.Errorf("%+v", j)
	}
	if ents, _ := os.ReadDir(r.WorkDir); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
	if rec.names() != "announced started finished" {
		t.Errorf("events %s", rec.names())
	}
}

func TestFailingJob(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.Report = executor.Report{Verdict: executor.Fail, Reason: `kernel printed "panic: fault"`, Healthy: true}
	j := queuedJob(t, r)
	r.Execute(context.Background(), j)
	c := gh.only(t)
	if c.Conclusion != "failure" || !strings.Contains(c.Output.Title, "panic: fault") || j.Verdict != "fail" {
		t.Fatalf("%+v %+v %+v", c, c.Output, j)
	}
	if len(gh.comments) != 0 {
		t.Error("commented without comment_on_pr")
	}
}

// A pass without a title of its own is worded by the controller.
func TestAPassWithoutATitle(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.Report = executortest.PassReport()
	r.Execute(context.Background(), queuedJob(t, r))
	if c := gh.only(t); c.Output.Title != "Passed in 20s" {
		t.Fatalf("%+v", c.Output)
	}
}

// What the executor says is worth knowing about the subject goes in a
// table: it cannot break the table or the comment.
func TestFactsCannotBreakTheTable(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.Facts = []executor.Fact{{Name: "a|b", Value: "x | `y`\nz"}}
	r.Execute(context.Background(), queuedJob(t, r))
	s := gh.only(t).Output.Summary
	if !strings.Contains(s, "| a/b | `x / 'y' z` |\n") {
		t.Fatalf("%s", s)
	}
}

// A run without what the executor tests is not the lab's business: no
// check run, no comment, nothing.
func TestNoArtifactOrKernelIsIgnored(t *testing.T) {
	for name, strip := range map[string]func(*fakeGH, *executortest.Fake){
		"nothing to test": func(_ *fakeGH, x *executortest.Fake) { x.InspectErr = nothingToTest() },
		"no artifact":     func(gh *fakeGH, _ *executortest.Fake) { gh.artifacts = gh.artifacts[:1] },
		"expired":         func(gh *fakeGH, _ *executortest.Fake) { gh.artifacts[1].Expired = true },
	} {
		t.Run(name, func(t *testing.T) {
			r, gh, x, rec := setup(t)
			strip(gh, x)
			j := queuedJob(t, r)
			if j.State != state.Skipped || j.CheckRunID != 0 || !strings.Contains(j.Reason, "riscv64") {
				t.Fatalf("%+v", j)
			}
			if len(gh.checks) != 0 || len(gh.comments) != 0 || len(gh.reactions) != 0 || len(x.Runs) != 0 {
				t.Fatalf("checks %v comments %q reactions %q runs %d", gh.checks, gh.comments, gh.reactions, len(x.Runs))
			}
			if ents, _ := os.ReadDir(r.WorkDir); len(ents) != 0 {
				t.Errorf("kept %v", ents)
			}
			if rec.names() != "skipped" {
				t.Errorf("events %s", rec.names())
			}
		})
	}
}

func TestRetestWithoutKernelIsAnswered(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.InspectErr = nothingToTest()
	j := &state.Job{Key: "run:1:1", RunID: 1, Attempt: 1, SHA: "abc", PR: 5, Comment: 100, State: state.Queued, Created: now}
	r.State.Put(j)
	if err := r.Queue(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(gh.checks) != 0 || j.State != state.Skipped {
		t.Fatalf("%+v %v", j, gh.checks)
	}
	if len(gh.comments) != 1 || gh.comments[0] != "#5 BeagleV-Fire lab: cannot retest: 9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz." ||
		strings.Join(gh.reactions, " ") != "100:confused" {
		t.Fatalf("comments %q reactions %q", gh.comments, gh.reactions)
	}
}

func TestQueuedArtifactIsNotDownloadedAgain(t *testing.T) {
	r, gh, x, _ := setup(t)
	j := queuedJob(t, r)
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if gh.downloads != 1 || len(x.Runs) != 1 || gh.only(t).Conclusion != "success" {
		t.Fatalf("%d downloads, %d runs", gh.downloads, len(x.Runs))
	}
}

// The kept artifact is only an optimisation: without it the artifact is
// downloaded again, and if it has expired by then the check is closed.
func TestArtifactGoneBeforeTheTest(t *testing.T) {
	r, gh, x, _ := setup(t)
	j := queuedJob(t, r)
	os.Remove(r.artifactPath(j))
	if _, err := r.Execute(context.Background(), j); err != nil || gh.downloads != 2 || len(x.Runs) != 1 || string(x.Runs[0].Data) != zipBytes {
		t.Fatalf("%v, %d downloads, %d runs", err, gh.downloads, len(x.Runs))
	}

	r, gh, x, _ = setup(t)
	j = queuedJob(t, r)
	os.Remove(r.artifactPath(j))
	gh.artifacts[1].Expired = true
	r.Execute(context.Background(), j)
	if c := gh.only(t); c.Conclusion != "skipped" || len(x.Runs) != 0 || j.State != state.Skipped {
		t.Fatalf("%+v, %d runs, %+v", c, len(x.Runs), j)
	}
}

// The artifact kept before a restart is used if the state remembers it,
// and replaced if not.
func TestAnArtifactTheStateDoesNotKnowIsDownloadedAgain(t *testing.T) {
	r, gh, _, _ := setup(t)
	j := queuedJob(t, r)
	j.Artifact = ""
	if _, err := r.Execute(context.Background(), j); err != nil || gh.downloads != 2 {
		t.Fatalf("%v, %d downloads", err, gh.downloads)
	}
}

// A build with nothing to test is not a failure of the lab or of the
// build: the check run, already announced, ends neutral, not skipped.
func TestNothingToTestAtTheTestEndsNeutral(t *testing.T) {
	r, gh, x, _ := setup(t)
	j := queuedJob(t, r)
	x.InspectErr = nothingToTest()
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || c.Output.Title != "No riscv64/9bvf in the build" ||
		!strings.Contains(c.Output.Summary, "9front-riscv64-abc has no riscv64/9bvf") || len(x.Runs) != 0 || j.State != state.Done {
		t.Fatalf("%+v %+v, %d runs, %+v", c, c.Output, len(x.Runs), j)
	}
}

func TestSweepRemovesStaleArtifacts(t *testing.T) {
	r, _, _, _ := setup(t)
	j := queuedJob(t, r)
	var stale []string
	for _, n := range []string{"artifact-run-9-1.zip", "artifact-123.part", "kernel-run-9-1", "userland-run-9-1"} {
		stale = append(stale, filepath.Join(r.WorkDir, n))
		os.WriteFile(stale[len(stale)-1], []byte("x"), 0600)
	}
	other := filepath.Join(r.WorkDir, "other")
	os.WriteFile(other, []byte("x"), 0600)
	r.Sweep()
	for _, f := range stale {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("kept %s", f)
		}
	}
	if _, err := os.Stat(r.artifactPath(j)); err != nil {
		t.Error("pending artifact removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("removed what is not an artifact")
	}
}

// What is wrong with the build is the build's failure: it does not use
// a try, and the executor is not asked to run it.
func TestAnUnusableArtifactFails(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.InspectErr = unusableKernel()
	j := queuedJob(t, r)
	if gh.only(t).Status != "queued" {
		t.Fatal("an artifact that cannot be tested is announced as any other")
	}
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || !healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	c := gh.only(t)
	if c.Conclusion != "failure" || c.Output.Title != "Kernel unusable" || !strings.Contains(c.Output.Summary, "RISC-V image header") ||
		len(x.Runs) != 0 || j.Tries != 0 || j.State != state.Done || j.Verdict != "fail" {
		t.Fatalf("%+v %+v, %d runs, %+v", c, c.Output, len(x.Runs), j)
	}
	if ents, _ := os.ReadDir(r.WorkDir); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

func TestInfraIsRetriedThenNeutral(t *testing.T) {
	r, gh, x, rec := setup(t)
	x.Report = executor.Report{Verdict: executor.Infra, Reason: "U-Boot did not run this job's ci.scr", Healthy: true}
	j := queuedJob(t, r)
	r.Execute(context.Background(), j)
	if j.State != state.Queued || j.Tries != 1 {
		t.Fatalf("after one try: %+v", j)
	}
	if c := gh.only(t); c.Status != "queued" || c.Output.Title != "Retrying" || !strings.Contains(c.Output.Summary, "ci.scr") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
	if _, err := os.Stat(r.artifactPath(j)); err != nil {
		t.Error("the artifact is not kept for the next try")
	}
	r.Execute(context.Background(), j)
	if j.State != state.Done || j.Tries != 2 || j.Verdict != "infra" {
		t.Fatalf("after two: %+v", j)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Summary, "ci.scr") || !strings.HasPrefix(c.Output.Title, "Lab problem: ") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
	if gh.downloads != 1 {
		t.Errorf("%d downloads", gh.downloads)
	}
	if rec.names() != "announced started retry started finished" {
		t.Errorf("events %s", rec.names())
	}
}

// An artifact that could not be read says nothing against the build,
// and the test bed was not used: it is the lab's trouble, and a try.
func TestTroubleReadingTheArtifactIsInfra(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.InspectErr = errors.New("open artifact: permission denied")
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || !healthy || j.State != state.Queued || j.Tries != 1 || len(x.Runs) != 0 {
		t.Fatalf("healthy=%v err=%v %+v, %d runs", healthy, err, j, len(x.Runs))
	}
	r.Execute(context.Background(), j)
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Title, "permission denied") || j.State != state.Done {
		t.Fatalf("%+v %+v", c, c.Output)
	}
}

// The contract: Run's error is the end of its context, nothing else.
// An executor that says otherwise has failed, and the test bed is in doubt.
func TestAnExecutorBreakingTheContractIsInfra(t *testing.T) {
	for name, tt := range map[string]struct {
		rep    executor.Report
		err    error
		reason string
	}{
		"error":         {executortest.PassReport(), errors.New("boom"), "executor: boom"},
		"no verdict":    {executor.Report{Verdict: "maybe", Healthy: true}, nil, `executor report: verdict "maybe"`},
		"no reason":     {executor.Report{Verdict: executor.Fail, Healthy: true}, nil, "executor report: verdict fail without a reason"},
		"log in a loop": {executor.Report{Verdict: executor.Pass, Log: []executor.Line{{At: time.Second}, {At: 0}}}, nil, "executor report: log line 1"},
	} {
		t.Run(name, func(t *testing.T) {
			r, gh, x, _ := setup(t)
			x.Report, x.RunErr = tt.rep, tt.err
			r.MaxTries = 1
			healthy, err := r.Execute(context.Background(), queuedJob(t, r))
			if c := gh.only(t); err != nil || healthy || c.Conclusion != "neutral" || !strings.Contains(c.Output.Summary, tt.reason) {
				t.Fatalf("healthy=%v err=%v %+v %+v", healthy, err, c, c.Output)
			}
		})
	}
}

func TestUnhealthyAfterJob(t *testing.T) {
	r, gh, x, _ := setup(t)
	rep := passing()
	rep.Healthy, rep.Health = false, "no login"
	x.Report = rep
	j := queuedJob(t, r)
	healthy, err := r.Execute(context.Background(), j)
	if err != nil || healthy {
		t.Fatalf("healthy=%v err=%v", healthy, err)
	}
	if j.State != state.Done {
		t.Errorf("the verdict stands: %+v", j)
	}
	if c := gh.only(t); c.Conclusion != "success" || !strings.Contains(c.Output.Summary, "The BeagleV-Fire did not come back up afterwards: no login") {
		t.Errorf("%+v", c.Output)
	}
}

func TestGitHubErrorLeavesTheJobToResume(t *testing.T) {
	r, gh, x, _ := setup(t)
	j := queuedJob(t, r)
	gh.fail = errors.New("502")
	_, err := r.Execute(context.Background(), j)
	if err == nil {
		t.Fatal("no error")
	}
	if !j.Pending() || len(x.Runs) != 0 || j.Tries != 0 {
		t.Fatalf("%+v, %d runs", j, len(x.Runs))
	}
}

// The context that ends the test leaves the job running, to be resumed
// by the next start.
func TestTheContextEndsTheTestWithoutAVerdict(t *testing.T) {
	r, gh, x, rec := setup(t)
	j := queuedJob(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	x.OnRun = func(context.Context, executor.Request) { cancel() }
	if _, err := r.Execute(ctx, j); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if c := gh.only(t); j.State != state.Running || j.Tries != 1 || c.Status != "in_progress" || strings.Contains(rec.names(), "finished") {
		t.Fatalf("%+v %+v", j, c)
	}
}

// What GitHub does not take at the end is not the test's: the job is done,
// and the loss is made known.
func TestAReportGitHubDoesNotTakeIsLogged(t *testing.T) {
	r, gh, x, rec := setup(t)
	j := queuedJob(t, r)
	x.OnRun = func(context.Context, executor.Request) { gh.fail = errors.New("502") }
	if _, err := r.Execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if j.State != state.Done || gh.checks[j.CheckRunID].Status != "in_progress" {
		t.Fatalf("%+v %+v", j, gh.checks[j.CheckRunID])
	}
	if l := rec.find("unreported", "job=run:1:1", "state=done", "err=502"); !strings.HasPrefix(l, "error ") {
		t.Fatalf("events %q", rec.lines)
	}
}

func TestRetestRepliesOnThePR(t *testing.T) {
	r, gh, x, _ := setup(t)
	x.Report = executor.Report{Verdict: executor.Fail, Reason: "panic", Healthy: true}
	j := &state.Job{Key: "retest:100", RunID: 1, SHA: "abc", PR: 5, Comment: 100, State: state.Queued, Created: now}
	r.State.Put(j)
	if err := r.Queue(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if strings.Join(gh.reactions, " ") != "100:eyes" {
		t.Errorf("reactions %q", gh.reactions)
	}
	r.Execute(context.Background(), j)
	if len(gh.comments) != 1 || !strings.HasPrefix(gh.comments[0], "#5 BeagleV-Fire lab, abc: **fail** — Failed: panic\n\n") {
		t.Fatalf("comments %q", gh.comments)
	}
}

func TestACourtesyThatFailsDoesNotStopTheJob(t *testing.T) {
	r, gh, _, rec := setup(t)
	j := &state.Job{Key: "retest:100", RunID: 1, SHA: "abc", PR: 5, Comment: 100, State: state.Queued, Created: now}
	r.State.Put(j)
	gh.fail = nil
	r.GH = &reactionFails{gh}
	if err := r.Queue(context.Background(), j); err != nil || j.CheckRunID == 0 {
		t.Fatalf("%v %+v", err, j)
	}
	if rec.names() != "reaction-failed announced" {
		t.Errorf("events %s", rec.names())
	}
}

type reactionFails struct{ *fakeGH }

func (reactionFails) AddReaction(context.Context, int64, string) error { return errors.New("403") }

func TestCommentOnPRFailures(t *testing.T) {
	r, gh, x, _ := setup(t)
	r.CommentOnPR = true
	x.Report = executor.Report{Verdict: executor.Fail, Reason: "panic", Healthy: true}
	j := queuedJob(t, r)
	j.PR = 9
	r.Execute(context.Background(), j)
	if len(gh.comments) != 1 || !strings.HasPrefix(gh.comments[0], "#9 ") {
		t.Fatalf("comments %q", gh.comments)
	}
}

func TestCommentOnPRIsOnlyForFailures(t *testing.T) {
	r, gh, _, _ := setup(t)
	r.CommentOnPR = true
	j := queuedJob(t, r)
	j.PR = 9
	r.Execute(context.Background(), j)
	if len(gh.comments) != 0 {
		t.Fatalf("comments %q", gh.comments)
	}
}

func TestAnswerRejectedRetest(t *testing.T) {
	r, gh, _, _ := setup(t)
	j := &state.Job{Key: "retest:103", PR: 6, Comment: 103, State: state.Skipped, Reason: "no completed run"}
	if err := r.Answer(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(gh.comments) != 1 || gh.comments[0] != "#6 BeagleV-Fire lab: cannot retest: no completed run." || strings.Join(gh.reactions, " ") != "103:confused" {
		t.Fatalf("%q %q", gh.comments, gh.reactions)
	}
}

func TestSupersededCheckRunIsSkipped(t *testing.T) {
	r, gh, _, rec := setup(t)
	j := queuedJob(t, r)
	j.State, j.Reason = state.Superseded, "superseded by run:2:1"
	if err := r.Close(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if c := gh.only(t); c.Conclusion != "skipped" || c.Output.Title != "Not tested" || !strings.Contains(c.Output.Summary, "run:2:1") {
		t.Fatalf("%+v", c)
	}
	if ents, _ := os.ReadDir(r.WorkDir); len(ents) != 0 || j.Artifact != "" {
		t.Errorf("kept %v for %q", ents, j.Artifact)
	}
	if l := rec.find("superseded", "job=run:1:1", "state=superseded"); l == "" {
		t.Errorf("events %q", rec.lines)
	}
}

func TestConsoleTextKeepsTheTailWithinGitHubsLimit(t *testing.T) {
	var ls []executor.Line
	for i := range 5000 {
		ls = append(ls, executor.Line{At: time.Duration(i) * time.Millisecond, Text: fmt.Sprintf("line %d %s", i, strings.Repeat("x", 40))})
	}
	s := consoleText(ls)
	if len(s) > github.MaxOutputBytes || !strings.HasPrefix(s, "(") || !strings.Contains(s, "\n```\n") ||
		!strings.HasSuffix(s, "line 4999 "+strings.Repeat("x", 40)+"\n```\n") {
		t.Fatalf("%d bytes: %.200q ... %q", len(s), s, s[len(s)-80:])
	}
}

func TestConsoleTextCannotEndTheCodeBlock(t *testing.T) {
	s := consoleText([]executor.Line{{At: time.Second, Text: "a ``` b"}})
	if strings.Count(s, "```") != 2 {
		t.Fatalf("%q", s)
	}
}
