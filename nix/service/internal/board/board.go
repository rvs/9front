// Package board runs one kernel on the BeagleV-Fire.
//
// A job stages the kernel and a U-Boot script, ci.scr, on the board's
// boot partition while the board runs Linux, power-cycles the board and
// classifies its console.  The board's own boot.scr loads ci.scr if
// there is one, deletes it and runs it, and otherwise boots Linux, so a
// job runs at most once.  After every job the board is power-cycled
// back into Linux, which doubles as a health check.
package board

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sync"
	"time"

	"bvflab/internal/console"
	"bvflab/internal/uimage"
)

type Config struct {
	OffTime      time.Duration // plug off before power on
	JobTimeout   time.Duration // power on to verdict
	Linger       time.Duration // keep capturing after the verdict, for panic dumps
	LinuxTimeout time.Duration // power on to Linux's LinuxReady line
	LinuxReady   *regexp.Regexp
	Pass, Fail   []*regexp.Regexp
	BootArgs     string // kernel command line, set as U-Boot's bootargs
	LoadCmd      string // U-Boot load command up to the address, e.g. "load mmc 0:${distro_bootpart}"
	KernelAddr   string // e.g. "0x80200000"
	FDTAddr      string // e.g. "0x8a000000"
	Dir          string // staging directory as U-Boot names it, e.g. "bvf/"
	DTB          string // device tree in Dir, provisioned once
	RecoverTries int    // power cycles to get back to Linux
}

type Power interface {
	On(context.Context) error
	Off(context.Context) error
}

type Console interface {
	ReadTimeout([]byte, time.Duration) (int, error)
	Discard() error
}

// Stager writes files to the board's Dir while it runs Linux.
type Stager interface {
	Stage(map[string][]byte) error
	Clear() error
}

type Board struct {
	Config  Config
	Power   Power
	Console Console
	Stager  Stager
}

type Job struct {
	Nonce  string    // identifies this job's boot on the console
	Kernel []byte    // a RISC-V Image
	RawLog io.Writer // receives every console byte of the job's boot; may be nil

	// Unless empty, these replace the Config's for this job.
	BootArgs   string
	Pass, Fail []*regexp.Regexp
	Timeout    time.Duration

	// The commit and its gzipped userland tarball, for a lab that
	// serves the kernel a root built from them; the Board ignores them.
	SHA      string
	Userland []byte
	// Script, if not nil, is an rc script the booted system runs
	// instead of the lab's tests; it needs a userland.
	Script []byte
}

type Report struct {
	console.Result
	Lines    []console.Line
	Duration time.Duration // power on to verdict
	Healthy  bool          // the board came back up in Linux afterwards
	Health   string        // why not
}

const maxLines = 20000

var (
	reBootArgs = regexp.MustCompile(`^[A-Za-z0-9 =!.,:/_*@+%-]*$`)
	reAddr     = regexp.MustCompile(`^(\$\{[a-z_]+\}|0x[0-9a-fA-F]+)$`)
	reLoad     = regexp.MustCompile(`^[a-z0-9]+( [a-z0-9]+)* [0-9a-z:${}_]+$`)
	rePath     = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)
	reNonce    = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// JobScript returns the text of ci.scr.  Everything interpolated is
// checked, since U-Boot's shell would expand quotes, $ and ;.
func JobScript(c Config, nonce string) (string, error) {
	switch {
	case !reNonce.MatchString(nonce):
		return "", fmt.Errorf("bad nonce %q", nonce)
	case !reBootArgs.MatchString(c.BootArgs):
		return "", fmt.Errorf("bootargs %q has characters U-Boot would interpret", c.BootArgs)
	case !reLoad.MatchString(c.LoadCmd):
		return "", fmt.Errorf("bad load command %q", c.LoadCmd)
	case !reAddr.MatchString(c.KernelAddr) || !reAddr.MatchString(c.FDTAddr):
		return "", fmt.Errorf("bad load address %q or %q", c.KernelAddr, c.FDTAddr)
	case !rePath.MatchString(c.Dir) || !rePath.MatchString(c.DTB) || c.DTB == "":
		return "", fmt.Errorf("bad path %q or %q", c.Dir, c.DTB)
	}
	l, k, f := c.LoadCmd, c.KernelAddr, c.FDTAddr
	return fmt.Sprintf(`echo BVF-LAB-JOB %s
setenv bootargs "%s"
if %s %s %skernel && %s %s %s%s; then
	booti %s - %s
	echo BVF-LAB-BOOTI-FAILED
else
	echo BVF-LAB-LOAD-FAILED
fi
`, nonce, c.BootArgs, l, k, c.Dir, l, f, c.Dir, c.DTB, k, f), nil
}

// Run boots job.Kernel and returns to Linux.  An error means the lab
// could not run the job at all.
func (b *Board) Run(ctx context.Context, job Job) (Report, error) {
	var r Report
	c := b.Config
	if job.BootArgs != "" {
		c.BootArgs = job.BootArgs
	}
	if job.Pass != nil {
		c.Pass = job.Pass
	}
	if job.Fail != nil {
		c.Fail = job.Fail
	}
	if job.Timeout != 0 {
		c.JobTimeout = job.Timeout
	}
	script, err := JobScript(c, job.Nonce)
	if err != nil {
		return r, err
	}
	if err := b.Stager.Clear(); err != nil {
		return r, fmt.Errorf("clear staged files: %w", err)
	}
	// Until the plug is off the board is in Linux and can be cleaned
	// up; after that U-Boot consumes ci.scr.
	cycled := false
	defer func() {
		if !cycled {
			b.Stager.Clear()
		}
	}()
	err = b.Stager.Stage(map[string][]byte{
		"kernel": job.Kernel,
		"ci.scr": uimage.Script(script, "nix "+job.Nonce, time.Now()),
	})
	if err != nil {
		return r, fmt.Errorf("stage files: %w", err)
	}

	cl := console.NewClassifier(console.Rules{Nonce: job.Nonce, Pass: c.Pass, Fail: c.Fail})
	var decidedAt time.Duration
	w, err := b.boot(ctx, &cycled, job.RawLog, c.JobTimeout, func(l console.Line) bool {
		if cl.Result().Verdict == console.Pending && cl.Feed(l) {
			decidedAt = l.At
		}
		return cl.Result().Verdict != console.Pending && l.At >= decidedAt+c.Linger
	}, func(at time.Duration) bool {
		return cl.Result().Verdict != console.Pending && at >= decidedAt+c.Linger
	})
	if err != nil {
		return r, err
	}
	r.Duration = w.elapsed
	if cl.Result().Verdict != console.Pending {
		r.Duration = decidedAt
	}
	r.Result = cl.Finish()
	r.Lines = w.lines

	r.Healthy, r.Health, err = b.bootLinux(ctx)
	return r, err
}

// Recover power-cycles the board into Linux.
func (b *Board) Recover(ctx context.Context) (bool, string) {
	ok, why, err := b.bootLinux(ctx)
	if err != nil {
		return false, err.Error()
	}
	return ok, why
}

// bootLinux power-cycles until Linux is up.  More than one cycle may
// be needed: a job left staged runs, and is consumed, first.
func (b *Board) bootLinux(ctx context.Context) (bool, string, error) {
	re := b.Config.LinuxReady
	tries := max(1, b.Config.RecoverTries)
	for range tries {
		var cycled bool
		w, err := b.boot(ctx, &cycled, nil, b.Config.LinuxTimeout, func(l console.Line) bool {
			return re.MatchString(l.Text)
		}, nil)
		if err != nil {
			return false, "", err
		}
		if w.done {
			return true, "", nil
		}
	}
	return false, fmt.Sprintf("no %q from Linux within %v in %d power cycles", re.String(), b.Config.LinuxTimeout, tries), nil
}

type watched struct {
	lines   []console.Line
	done    bool
	elapsed time.Duration
}

type rx struct {
	at   time.Duration
	data []byte
	err  error
}

// boot power-cycles the board and feeds console lines to done until it
// returns true or timeout passes.  tick, if not nil, is also polled
// between lines so that a lingering verdict can end the watch.
// *cycled is set once the plug is off.
func (b *Board) boot(ctx context.Context, cycled *bool, raw io.Writer, timeout time.Duration,
	done func(console.Line) bool, tick func(time.Duration) bool) (watched, error) {
	var w watched
	if err := b.Power.Off(ctx); err != nil {
		return w, err
	}
	*cycled = true
	if err := sleep(ctx, b.Config.OffTime); err != nil {
		return w, err
	}
	if err := b.Console.Discard(); err != nil {
		return w, fmt.Errorf("discard console input: %w", err)
	}

	// Read concurrently with switching the plug on: the board starts
	// talking before the plug's controller returns.
	t0 := time.Now()
	ch := make(chan rx, 1024)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// a full ch must not keep the reader from seeing stop
		send := func(r rx) bool {
			select {
			case ch <- r:
				return true
			case <-stop:
				return false
			}
		}
		buf := make([]byte, 4096)
		for {
			select {
			case <-stop:
				return
			default:
			}
			n, err := b.Console.ReadTimeout(buf, 50*time.Millisecond)
			if n > 0 && !send(rx{at: time.Since(t0), data: append([]byte(nil), buf[:n]...)}) {
				return
			}
			if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				send(rx{at: time.Since(t0), err: err})
				return
			}
		}
	}()
	defer func() {
		close(stop)
		wg.Wait()
	}()
	if err := b.Power.On(ctx); err != nil {
		return w, err
	}

	period := min(50*time.Millisecond, max(time.Millisecond, timeout/20))
	idle := 4 * period
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	var sp console.Splitter
	last := time.Duration(0)
	emit := func(l console.Line) {
		if len(w.lines) >= maxLines {
			w.lines = append(w.lines[:0], w.lines[maxLines/2:]...)
		}
		w.lines = append(w.lines, l)
		if !w.done && done(l) {
			w.done = true
		}
	}
	for !w.done {
		select {
		case <-ctx.Done():
			return w, ctx.Err()
		case c := <-ch:
			if c.err != nil {
				return w, fmt.Errorf("console: %w", c.err)
			}
			if raw != nil {
				raw.Write(c.data)
			}
			sp.Write(c.data, c.at, emit)
			last = c.at
		case <-ticker.C:
			now := time.Since(t0)
			if now-last >= idle {
				sp.Flush(now, emit)
			}
			if !w.done && tick != nil && tick(now) {
				w.done = true
			}
			if !w.done && now >= timeout {
				w.elapsed = now
				return w, nil
			}
		}
	}
	w.elapsed = time.Since(t0)
	return w, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
