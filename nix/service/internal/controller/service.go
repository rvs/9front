package controller

import (
	"context"
	"errors"
	"time"

	"bvflab/internal/github"
	"bvflab/internal/state"
)

// Lister is what the service needs of the API to find work.
type Lister interface {
	ListRuns(ctx context.Context, workflow string, f github.RunFilter) ([]github.Run, error)
	ListOpenPRs(ctx context.Context) ([]github.PullRequest, error)
	ListIssueComments(ctx context.Context, since time.Time) ([]github.Comment, error)
}

// Service polls GitHub for work and runs it, one job at a time.
type Service struct {
	GH          Lister
	Runner      *Runner
	Policy      Policy
	Workflow    string
	Interval    time.Duration // between polls when idle
	BrokenDelay time.Duration // between recovery attempts of a test bed that stays down
	Keep        time.Duration // how long finished jobs are remembered
	// Sleep waits between polls and returns early with ctx's error;
	// nil sleeps for as long as it is told.
	Sleep func(ctx context.Context, d time.Duration) error

	recover    string // why the test bed is to be recovered before the next job, "" if it is not
	down       bool   // the last recovery failed
	lastRescue time.Time
}

// Start prepares to resume after a restart: a job that was running was
// interrupted and left the test bed in an unknown state.
func (s *Service) Start() {
	for _, j := range s.Runner.State.Pending() {
		if j.State == state.Running {
			s.recover = "restart"
			s.Runner.emit(EvResumed, j, "tries", j.Tries)
		}
	}
}

// Poll plans new jobs from GitHub and announces them.
func (s *Service) Poll(ctx context.Context) error {
	r := s.Runner
	st := r.State
	now := r.now()
	if st.CommentsSince.IsZero() {
		st.CommentsSince = now
	}
	runs, err := s.GH.ListRuns(ctx, s.Workflow, github.RunFilter{Status: "completed", CreatedSince: now.Add(-s.Policy.MaxAge)})
	if err != nil {
		return err
	}
	prs, err := s.GH.ListOpenPRs(ctx)
	if err != nil {
		return err
	}
	comments, err := s.GH.ListIssueComments(ctx, st.CommentsSince)
	if err != nil {
		return err
	}
	p := Plan(runs, prs, comments, st, s.Policy, now)
	for _, j := range p.New {
		st.Put(j)
		r.emit(EvFound, j, "sha", j.SHA, "branch", j.Branch, "pr", j.PR)
	}
	for _, j := range p.Rejected {
		st.Put(j)
	}
	st.CommentsSince = p.CommentsSince
	superseded := Supersede(st)
	st.Prune(now, s.Keep)
	if err := st.Save(); err != nil {
		return err
	}

	var errs []error
	for _, j := range p.New {
		if j.State == state.Queued {
			errs = append(errs, r.Queue(ctx, j))
		}
	}
	for _, j := range p.Rejected {
		r.emit(EvRefused, j, "pr", j.PR, "reason", j.Reason)
		errs = append(errs, r.Answer(ctx, j))
	}
	for _, j := range superseded {
		errs = append(errs, r.Close(ctx, j))
	}
	r.Sweep()
	return errors.Join(errs...)
}

// Step runs the next pending job, if the test bed can take it, and
// reports whether it did.
func (s *Service) Step(ctx context.Context) (bool, error) {
	r := s.Runner
	p := r.State.Pending()
	if len(p) == 0 {
		return false, nil
	}
	j := p[0]
	if j.State == state.Running && j.Tries >= r.MaxTries {
		r.emit(EvInterrupted, j, "tries", j.Tries)
		return false, r.finish(ctx, j, interrupted())
	}
	if s.recover != "" {
		if s.down && r.now().Sub(s.lastRescue) < s.BrokenDelay {
			return false, nil
		}
		s.lastRescue = r.now()
		r.emit(EvRecovering, nil, "because", s.recover)
		ok, why := r.Exec.Recover(ctx)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !ok {
			if !s.down {
				r.emit(EvDown, nil, "why", why)
			}
			s.recover, s.down = "down", true
			return false, nil
		}
		if s.down {
			r.emit(EvUp, nil)
		}
		s.recover, s.down = "", false
	}
	healthy, err := r.Execute(ctx, j)
	if !healthy {
		s.recover = "unhealthy"
	}
	return true, err
}

// Run polls and runs jobs until ctx is done.
func (s *Service) Run(ctx context.Context) error {
	sleep := s.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	r := s.Runner
	r.emit(EvServing, nil, "interval", s.Interval, "pending", len(r.State.Pending()))
	s.Start()
	for {
		wait := s.Interval
		if err := s.Poll(ctx); err != nil && ctx.Err() == nil {
			r.emit(EvPollFailed, nil, "err", err)
			wait = backoff(err, wait)
		}
		ran, err := s.Step(ctx)
		if err != nil && ctx.Err() == nil {
			r.emit(EvStepFailed, nil, "err", err)
			wait = backoff(err, wait)
		}
		if ctx.Err() != nil {
			r.emit(EvStopped, nil, "why", ctx.Err())
			return ctx.Err()
		}
		if ran && err == nil {
			continue
		}
		if err := sleep(ctx, wait); err != nil {
			r.emit(EvStopped, nil, "why", err)
			return err
		}
	}
}

// backoff is how long to wait after err: at least what GitHub asks for.
func backoff(err error, wait time.Duration) time.Duration {
	if d, ok := github.RetryAfter(err); ok && d > wait {
		return d
	}
	return wait
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
