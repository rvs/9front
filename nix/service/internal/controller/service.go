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
	BrokenDelay time.Duration // between recovery attempts of a board that stays down
	Keep        time.Duration // how long finished jobs are remembered

	unhealthy  bool // recover the board before the next job
	broken     bool // recovery failed
	lastRescue time.Time
	sleep      func(ctx context.Context, d time.Duration) error
}

// Start prepares to resume after a restart: a job that was running was
// interrupted and left the board in an unknown state.
func (s *Service) Start() {
	for _, j := range s.Runner.State.Pending() {
		if j.State == state.Running {
			s.unhealthy = true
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
		if j.State != state.Queued {
			continue
		}
		r.log().Info("queued", "job", j.Key, "sha", j.SHA, "branch", j.Branch, "pr", j.PR)
		errs = append(errs, r.Queue(ctx, j))
	}
	for _, j := range p.Rejected {
		r.log().Info("retest refused", "job", j.Key, "pr", j.PR, "reason", j.Reason)
		errs = append(errs, r.Answer(ctx, j))
	}
	for _, j := range superseded {
		errs = append(errs, r.Close(ctx, j))
	}
	r.Sweep()
	return errors.Join(errs...)
}

// Step runs the next pending job, if the board can take it, and
// reports whether it did.
func (s *Service) Step(ctx context.Context) (bool, error) {
	r := s.Runner
	p := r.State.Pending()
	if len(p) == 0 {
		return false, nil
	}
	j := p[0]
	if j.State == state.Running && j.Tries >= r.MaxTries {
		return false, r.finish(ctx, j, "neutral", "", "Test interrupted",
			"The lab stopped while testing this kernel, too often to try again.", "")
	}
	if s.unhealthy || s.broken {
		if s.broken && r.now().Sub(s.lastRescue) < s.BrokenDelay {
			return false, nil
		}
		s.lastRescue = r.now()
		ok, why := r.Board.Recover(ctx)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !ok {
			if !s.broken {
				r.log().Error("board is down", "reason", why)
			}
			s.broken = true
			return false, nil
		}
		if s.broken {
			r.log().Info("board is back")
		}
		s.unhealthy, s.broken = false, false
	}
	healthy, err := r.Execute(ctx, j)
	s.unhealthy = !healthy
	return true, err
}

// Run polls and runs jobs until ctx is done.
func (s *Service) Run(ctx context.Context) error {
	sleep := s.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	log := s.Runner.log()
	s.Start()
	for {
		wait := s.Interval
		if err := s.Poll(ctx); err != nil {
			log.Warn("poll", "err", err)
			if d, ok := github.RetryAfter(err); ok && d > wait {
				wait = d
			}
		}
		ran, err := s.Step(ctx)
		if err != nil {
			log.Warn("job", "err", err)
			if d, ok := github.RetryAfter(err); ok && d > wait {
				wait = d
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ran && err == nil {
			continue
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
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
