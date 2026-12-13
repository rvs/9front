package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"bvflab/internal/executor/executortest"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

func newService(t *testing.T) (*Service, *fakeGH, *executortest.Fake) {
	r, gh, x, _ := setup(t)
	s := &Service{GH: gh, Runner: r, Policy: policy(), Workflow: "kernel.yml",
		Interval: time.Minute, BrokenDelay: 10 * time.Minute, Keep: 30 * 24 * time.Hour}
	return s, gh, x
}

func TestPollQueuesNewRunsOnce(t *testing.T) {
	s, gh, _ := newService(t)
	gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
	ctx := context.Background()
	if err := s.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	p := s.Runner.State.Pending()
	if len(p) != 1 || p[0].Key != "run:1:1" || p[0].CheckRunID == 0 || len(gh.checks) != 1 {
		t.Fatalf("pending %v, %d check runs", keys(p), len(gh.checks))
	}
}

func TestPollIgnoresRunsWithoutTheKernel(t *testing.T) {
	s, gh, x := newService(t)
	x.InspectErr = nothingToTest()
	gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
	ctx := context.Background()
	for range 2 {
		if err := s.Poll(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Runner.State.Pending()) != 0 || len(gh.checks) != 0 || len(gh.comments) != 0 || len(x.Runs) != 0 || gh.downloads != 1 {
		t.Fatalf("pending %v, %d check runs, %q, %d boots, %d downloads",
			keys(s.Runner.State.Pending()), len(gh.checks), gh.comments, len(x.Runs), gh.downloads)
	}
}

func TestFirstPollDoesNotReplayOldComments(t *testing.T) {
	s, gh, _ := newService(t)
	s.Runner.State.CommentsSince = time.Time{}
	gh.prs = []github.PullRequest{{Number: 5, HeadSHA: "abc"}}
	if err := s.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.Runner.State.CommentsSince; !got.Equal(now) {
		t.Fatalf("comments since %v", got)
	}
}

func TestPollAnswersRejectedRetestsOnce(t *testing.T) {
	s, gh, _ := newService(t)
	s.Runner.State.CommentsSince = now.Add(-time.Hour)
	c := comment(100, 77, "/bvf-lab retest", "OWNER")
	gh.issueCmts = []github.Comment{c}
	ctx := context.Background()
	s.Poll(ctx)
	s.Poll(ctx)
	if len(gh.comments) != 1 || !strings.Contains(gh.comments[0], "not an open pull request") {
		t.Fatalf("%q", gh.comments)
	}
	if j := s.Runner.State.Get("retest:100"); j == nil || j.State != state.Skipped {
		t.Fatalf("%+v", j)
	}
	if !s.Runner.State.CommentsSince.Equal(c.UpdatedAt) {
		t.Errorf("comments since %v", s.Runner.State.CommentsSince)
	}
}

func TestPollClosesSupersededJobs(t *testing.T) {
	s, gh, _ := newService(t)
	gh.runs = []github.Run{push(1, "abc", "main", 2*time.Hour)}
	ctx := context.Background()
	s.Poll(ctx)
	gh.runs = append(gh.runs, push(2, "def", "main", time.Hour))
	s.Poll(ctx)
	old := s.Runner.State.Get("run:1:1")
	if old.State != state.Superseded || gh.checks[old.CheckRunID].Conclusion != "skipped" {
		t.Fatalf("%+v %+v", old, gh.checks[old.CheckRunID])
	}
}

func TestPollGitHubErrorKeepsState(t *testing.T) {
	s, gh, _ := newService(t)
	gh.fail = errors.New("502")
	gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
	if err := s.Poll(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if len(s.Runner.State.Jobs) != 0 {
		t.Fatal("planned without the full picture")
	}
}

func TestStepRunsTheOldestJob(t *testing.T) {
	s, gh, x := newService(t)
	gh.runs = []github.Run{push(2, "def", "dev", time.Hour), push(1, "abc", "main", 2*time.Hour)}
	ctx := context.Background()
	if err := s.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	ran, err := s.Step(ctx)
	if err != nil || !ran {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	if j := s.Runner.State.Get("run:1:1"); j.State != state.Done || len(x.Runs) != 1 {
		t.Fatalf("%+v", j)
	}
	s.Step(ctx)
	ran, _ = s.Step(ctx)
	if ran || len(x.Runs) != 2 {
		t.Fatalf("ran=%v, %d boots", ran, len(x.Runs))
	}
}

func TestStepRecoversAnUnhealthyBoardFirst(t *testing.T) {
	s, gh, x := newService(t)
	rep := passing()
	rep.Healthy, rep.Health = false, "no login"
	x.Report = rep
	gh.runs = []github.Run{push(2, "def", "dev", time.Hour), push(1, "abc", "main", 2*time.Hour)}
	ctx := context.Background()
	s.Poll(ctx)
	s.Step(ctx)
	if x.Recovers != 0 {
		t.Fatal("recovered before it was needed")
	}
	s.Step(ctx)
	if x.Recovers != 1 || len(x.Runs) != 2 {
		t.Fatalf("recover %d, runs %d", x.Recovers, len(x.Runs))
	}
}

func TestStepWaitsOutABrokenBoard(t *testing.T) {
	s, gh, x := newService(t)
	clock := now
	s.Runner.Now = func() time.Time { return clock }
	s.recover, s.down = "down", true
	x.Down, x.Why = true, "no login"
	gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
	ctx := context.Background()
	s.Poll(ctx)
	if ran, _ := s.Step(ctx); ran || x.Recovers != 1 || len(x.Runs) != 0 {
		t.Fatalf("ran=%v recover %d runs %d", ran, x.Recovers, len(x.Runs))
	}
	clock = clock.Add(5 * time.Minute)
	s.Step(ctx)
	if x.Recovers != 1 {
		t.Fatal("tried again too soon")
	}
	x.Down = false
	clock = clock.Add(6 * time.Minute)
	if ran, _ := s.Step(ctx); !ran || x.Recovers != 2 || len(x.Runs) != 1 {
		t.Fatalf("ran=%v recover %d runs %d", ran, x.Recovers, len(x.Runs))
	}
}

func TestStartRecoversAfterAnInterruptedJob(t *testing.T) {
	s, _, x := newService(t)
	st := s.Runner.State
	st.Put(&state.Job{Key: "run:1:1", RunID: 1, SHA: "abc", State: state.Running, Tries: 1, CheckRunID: 0, Created: now})
	s.Start()
	s.Step(context.Background())
	if x.Recovers != 1 || len(x.Runs) != 1 {
		t.Fatalf("recover %d boots %d", x.Recovers, len(x.Runs))
	}
}

func TestJobThatKeepsInterruptingIsGivenUp(t *testing.T) {
	s, gh, x := newService(t)
	st := s.Runner.State
	j := &state.Job{Key: "run:1:1", RunID: 1, SHA: "abc", State: state.Running, Tries: s.Runner.MaxTries, Created: now}
	st.Put(j)
	s.Start()
	s.Step(context.Background())
	if len(x.Runs) != 0 || j.State != state.Done {
		t.Fatalf("boots %d, %+v", len(x.Runs), j)
	}
	if c := gh.only(t); c.Conclusion != "neutral" || !strings.Contains(c.Output.Title, "interrupted") {
		t.Fatalf("%+v %+v", c, c.Output)
	}
}

// GitHub failing before the boot is no reason to give the job up.
func TestGitHubBlipsBeforeTheBootDoNotUseUpTheTries(t *testing.T) {
	s, gh, x := newService(t)
	j := queuedJob(t, s.Runner)
	ctx := context.Background()
	gh.fail = errors.New("502")
	for range s.Runner.MaxTries + 1 {
		if _, err := s.Step(ctx); err == nil {
			t.Fatal("no error")
		}
	}
	gh.fail = nil
	if _, err := s.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(x.Runs) != 1 || j.State != state.Done || j.Tries != 1 {
		t.Fatalf("boots %d, %+v", len(x.Runs), j)
	}
	if c := gh.only(t); c.Conclusion != "success" {
		t.Fatalf("%+v %+v", c, c.Output)
	}
}

func TestRunStopsWithTheContext(t *testing.T) {
	s, gh, x := newService(t)
	gh.runs = []github.Run{push(1, "abc", "main", time.Hour)}
	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	s.Sleep = func(ctx context.Context, d time.Duration) error {
		polls++
		if polls == 3 {
			cancel()
		}
		return ctx.Err()
	}
	if err := s.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(x.Runs) != 1 || gh.listed < 3 {
		t.Fatalf("boots %d, listed %d", len(x.Runs), gh.listed)
	}
}

func TestRunBacksOffWhenRateLimited(t *testing.T) {
	s, gh, _ := newService(t)
	gh.fail = &github.APIError{StatusCode: 403, RateLimited: true, RetryAfter: 7 * time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	var waits []time.Duration
	s.Sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		cancel()
		return ctx.Err()
	}
	s.Run(ctx)
	if len(waits) != 1 || waits[0] != 7*time.Minute {
		t.Fatalf("%v", waits)
	}
}

func TestPollDoesNotAnnounceWhatItSupersedes(t *testing.T) {
	s, gh, _ := newService(t)
	gh.runs = []github.Run{push(2, "def", "main", time.Hour), push(1, "abc", "main", 2*time.Hour)}
	s.Poll(context.Background())
	if c := gh.only(t); c.HeadSHA != "def" {
		t.Fatalf("%+v", c)
	}
}

func TestRunDoesNotSleepBetweenJobs(t *testing.T) {
	s, gh, x := newService(t)
	gh.runs = []github.Run{push(2, "def", "dev", time.Hour), push(1, "abc", "main", 2*time.Hour)}
	ctx, cancel := context.WithCancel(context.Background())
	s.Sleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return ctx.Err()
	}
	s.Run(ctx)
	if len(x.Runs) != 2 {
		t.Fatalf("%d boots before the first sleep", len(x.Runs))
	}
}
