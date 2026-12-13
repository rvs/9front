package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"time"

	"bvflab/internal/board"
)

type Board interface {
	Run(ctx context.Context, j board.Job) (board.Report, error)
	Recover(ctx context.Context) (bool, string)
}

// Userland is how the agent runs userland jobs: the kernel boots with
// BootArgs, mounts the root that Roots built and runs its tests.
type Userland struct {
	Roots    Roots
	BootArgs string
	Fail     []*regexp.Regexp // besides the tests' own failure marker
	Timeout  time.Duration
}

// Agent runs spooled jobs one at a time and keeps the board in Linux
// between them.
type Agent struct {
	Spool       *Spool
	Board       Board
	Userland    *Userland                       // nil if the agent runs kernel-only jobs only
	Check       func(ctx context.Context) error // cheap test that the board is up in Linux
	Poll        time.Duration                   // spool scan interval when idle
	BrokenDelay time.Duration                   // between recoveries of a board that stays down
	Keep        time.Duration                   // how long finished jobs stay in the spool
	Now         func() time.Time
	Log         *slog.Logger

	unhealthy  bool
	broken     bool
	lastRescue time.Time
	health     string
	sleep      func(ctx context.Context, d time.Duration) error
}

func (a *Agent) log() *slog.Logger {
	if a.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return a.Log
}

func (a *Agent) setHealth(state, reason string) {
	if state == a.health {
		return
	}
	a.health = state
	if err := a.Spool.SetHealth(Health{State: state, Reason: reason, Since: a.Now().UTC()}); err != nil {
		a.log().Error("health", "err", err)
	}
}

// Start finishes interrupted jobs and finds out whether the board is
// up: after a restart its state is unknown.
func (a *Agent) Start(ctx context.Context) error {
	n, err := a.Spool.Interrupted()
	if err != nil {
		return err
	}
	if n > 0 || a.Check == nil || a.Check(ctx) != nil {
		a.unhealthy = true
		a.setHealth("recovering", "")
	} else {
		a.setHealth("ok", "")
	}
	return nil
}

// Step recovers the board if needed, else runs the next job; it
// reports whether it did anything.
func (a *Agent) Step(ctx context.Context) bool {
	now := a.Now()
	if a.unhealthy || a.broken {
		if a.broken && now.Sub(a.lastRescue) < a.BrokenDelay {
			return false
		}
		a.lastRescue = now
		if !a.broken {
			a.setHealth("recovering", "")
		}
		ok, why := a.Board.Recover(ctx)
		if ctx.Err() != nil {
			return false
		}
		if !ok {
			a.log().Error("board is down", "reason", why)
			a.broken = true
			a.setHealth("broken", why)
			return true
		}
		a.log().Info("board is up")
		a.unhealthy, a.broken = false, false
		a.setHealth("ok", "")
		return true
	}
	j, err := a.Spool.Next()
	if err != nil {
		a.log().Error("spool", "err", err)
		return false
	}
	id := j.ID
	if id == "" {
		a.Spool.Prune(now, a.Keep)
		return false
	}
	a.log().Info("job", "id", id, "bytes", len(j.Kernel), "userland", j.Userland != "")
	bj := board.Job{Nonce: id, Kernel: j.Kernel}
	if j.Userland != "" {
		if err := a.prepare(ctx, j, &bj); err != nil {
			if ctx.Err() != nil {
				return false
			}
			a.log().Error("job", "id", id, "err", err)
			a.Spool.Finish(id, board.Report{Healthy: true}, err)
			return true
		}
	}
	raw, err := os.Create(a.Spool.RawPath(id))
	if err != nil {
		a.Spool.Finish(id, board.Report{}, err)
		return true
	}
	bj.RawLog = raw
	rep, err := a.Board.Run(ctx, bj)
	raw.Close()
	if ctx.Err() != nil {
		return false // left running; Start finishes it after the restart
	}
	if ferr := a.Spool.Finish(id, rep, err); ferr != nil {
		a.log().Error("spool", "err", ferr)
	}
	a.log().Info("job done", "id", id, "verdict", rep.Verdict, "reason", rep.Reason, "healthy", rep.Healthy, "err", err)
	if err != nil || !rep.Healthy {
		a.unhealthy = true
		a.setHealth("recovering", rep.Health)
	}
	return true
}

// prepare builds a userland job's root and sets how its kernel boots
// and what passes.
func (a *Agent) prepare(ctx context.Context, j Job, bj *board.Job) error {
	u := a.Userland
	if u == nil {
		return errors.New("this lab agent does not run userland tests")
	}
	if err := u.Roots.Prepare(ctx, j.ID, j.Userland, j.Script); err != nil {
		return fmt.Errorf("build the root: %w", err)
	}
	bj.BootArgs, bj.Timeout = u.BootArgs, u.Timeout
	bj.Pass = []*regexp.Regexp{regexp.MustCompile(`^BVF-LAB-TESTS-PASS ` + regexp.QuoteMeta(j.ID) + `$`)}
	bj.Fail = append(slices.Clone(u.Fail), regexp.MustCompile(`^BVF-LAB-TESTS-FAIL `+regexp.QuoteMeta(j.ID)+`\b`))
	return nil
}

func (a *Agent) Run(ctx context.Context) error {
	sleep := a.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	if err := a.Start(ctx); err != nil {
		return err
	}
	for {
		if a.Step(ctx) {
			continue
		}
		if err := sleep(ctx, a.Poll); err != nil {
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
