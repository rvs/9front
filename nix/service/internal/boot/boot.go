// Package boot is the life of one boot, whatever the machine is: a board
// that U-Boot starts, a card that a host loads, an emulator.  What differs
// between machines is how the kernel gets there and how the machine is
// started and stopped, which is the machine's style; what is the same is
// reading the console, judging it, and the logs and times of the report.
//
// A style is a Machine: Prepare takes the machine for one job and
// returns a Boot, whose Start runs the kernel and whose Stop puts the
// machine back at rest.  Run does the rest, the same for every style:
//
//	Prepare	claim the machine, open its console, put the images in place
//	Start	run the kernel, with the console already being read
//	watch	feed the console to a judge until it decides, or time runs out
//	Stop	end the boot and bring the machine back to rest; its health
//
// A machine that is not a board, an emulator, is a style too: its
// Prepare makes the command line and its Start runs it.
//
// Run judges the console by its markers.  Drive is for tests that type
// at the console and wait for what it prints, on any style whose console
// can be typed at.
package boot

import (
	"context"
	"io"
	"regexp"
	"time"

	"nixy/internal/console"
)

// A Job is one boot of one kernel.
type Job struct {
	Nonce  string    // identifies this boot on the console
	Kernel []byte    // the kernel image to boot
	RawLog io.Writer // receives every console byte of the boot; may be nil

	// Unless empty, these replace the machine's for this job.
	BootArgs   string
	Pass, Fail []*regexp.Regexp
	Timeout    time.Duration

	// The gzipped tarball of a complete root, for a lab that serves
	// it to the kernel; a machine that mounts a root of its own makes
	// it one, and the others ignore it.
	Userland []byte
	// Script, if not nil, is an rc script the booted system runs
	// instead of the lab's tests; it needs a userland.
	Script []byte
	// NetRoot, if not empty, is the IPv4 address of a 9P server on
	// port 564, from where the caller is, that the kernel mounts as
	// its root over tcp instead of the machine's own root, unless
	// BootArgs replace the command line.  Only a machine that can
	// reach one is given it.
	NetRoot string
	// RootSpec is the aname of NetRoot's tree, its main one if empty.
	RootSpec string
}

// Markers returns the patterns that decide a boot: the job's if it has
// any, else the target's, else the style's own.
func Markers(job, target, style []*regexp.Regexp) []*regexp.Regexp {
	switch {
	case job != nil:
		return job
	case target != nil:
		return target
	}
	return style
}

// A Report is how a boot went.
type Report struct {
	console.Result
	Lines    []console.Line
	Duration time.Duration // start to verdict
	Healthy  bool          // the machine is at rest and can boot again
	Health   string        // why not
}

// A Machine is a place where kernels are booted: a style of booting with
// the parameters of one target.
type Machine interface {
	// Prepare takes the machine for job.  It checks that the machine
	// is free, opens the console, puts the images where the machine
	// will find them and leaves the machine not running.  Nothing it
	// did stays if it fails.
	Prepare(ctx context.Context, job Job) (*Boot, error)

	// Recover brings the machine to rest, for after a failure that
	// left it in an unknown state, and reports whether it can boot.
	Recover(ctx context.Context) (ok bool, why string)
}

// A Runner boots jobs and keeps its machine fit to: a Machine under Run,
// or an agent that has one in another host.
type Runner interface {
	Run(ctx context.Context, job Job) (Report, error)
	Recover(ctx context.Context) (ok bool, why string)
}

// Runs is the Runner of m.
func Runs(m Machine) Runner { return runner{m} }

type runner struct{ Machine }

func (r runner) Run(ctx context.Context, job Job) (Report, error) { return Run(ctx, r.Machine, job) }

// A Boot is a machine prepared for one job.
type Boot struct {
	// Console is read from before Start is called, since a machine
	// prints as soon as it runs.
	Console Console
	// Start runs the kernel.
	Start func(ctx context.Context) error
	// Stop ends the boot and brings the machine back to rest; ok
	// says whether it is ready for the next one.  It is called when
	// the boot has been watched to its end, and not when the job
	// failed to start or the watch broke off: Close is.
	Stop func(ctx context.Context) (ok bool, why string, err error)
	// Input is where a driver types at the console; nil for a machine
	// that cannot be typed at.
	Input io.Writer
	// Close frees what Prepare took, the console, a process, files.
	// It is called once, whatever happened, after Stop.
	Close func()
	// Log, if not nil, is where the machine keeps what its console
	// prints, besides the job's RawLog.
	Log io.Writer

	Timeout time.Duration // start to verdict
	Linger  time.Duration // how long the console is read after the verdict, for a panic's dump

	// Judge classifies the console.  If nil, console.NewDirect with
	// the job's markers.
	Judge console.Judge
}

// Run boots job on m and judges the console by the markers.  An error
// means the machine could not run the job at all.
func Run(ctx context.Context, m Machine, job Job) (Report, error) {
	var r Report
	b, err := m.Prepare(ctx, job)
	if err != nil {
		return r, err
	}
	if b.Close != nil {
		defer b.Close()
	}
	j := b.Judge
	if j == nil {
		j = console.NewDirect(console.Rules{Nonce: job.Nonce, Pass: job.Pass, Fail: job.Fail})
	}
	var decidedAt time.Duration
	lingered := func(at time.Duration) bool {
		return j.Result().Verdict != console.Pending && at >= decidedAt+b.Linger
	}
	w, err := Watch(ctx, b.Console, func() error { return b.Start(ctx) }, tee(job.RawLog, b.Log), b.Timeout,
		func(l console.Line) bool {
			if j.Result().Verdict == console.Pending && j.Feed(l) {
				decidedAt = l.At
			}
			return lingered(l.At)
		}, lingered)
	if err != nil {
		return r, err
	}
	r.Duration = w.Elapsed
	decided := j.Result().Verdict != console.Pending
	if decided {
		r.Duration = decidedAt
	}
	r.Result = j.Finish()
	if w.Closed && !decided {
		r.Reason += " (the machine closed its console)"
	}
	r.Lines = w.Lines
	r.Healthy, r.Health, err = b.Stop(ctx)
	return r, err
}

// tee is a writer to those of ws that are not nil, or nil.
func tee(ws ...io.Writer) io.Writer {
	var l []io.Writer
	for _, w := range ws {
		if w != nil {
			l = append(l, w)
		}
	}
	switch len(l) {
	case 0:
		return nil
	case 1:
		return l[0]
	}
	return io.MultiWriter(l...)
}
