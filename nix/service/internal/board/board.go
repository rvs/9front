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
	"fmt"
	"io"
	"regexp"
	"time"

	"nixy/internal/boot"
	"nixy/internal/console"
	"nixy/internal/uimage"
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
	Input   io.Writer // where a person types at the console; nil if no one does
}

// A Job and a Report are the engine's.
type (
	Job    = boot.Job
	Report = boot.Report
)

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
	return fmt.Sprintf(`echo NIXY-JOB %s
setenv bootargs "%s"
if %s %s %skernel && %s %s %s%s; then
	booti %s - %s
	echo NIXY-BOOTI-FAILED
else
	echo NIXY-LOAD-FAILED
fi
`, nonce, c.BootArgs, l, k, c.Dir, l, f, c.Dir, c.DTB, k, f), nil
}

// NetRootArgs is the command line of a kernel that mounts its root
// from the 9P server at addr, port 564, as a terminal of glenda's:
// the tree spec, or the main one if spec is empty.
func NetRootArgs(addr, spec string) string {
	s := "console=0 nobootprompt=tcp fs=" + addr + " auth=" + addr + " user=glenda service=terminal"
	if spec != "" {
		s += " rootspec=" + spec
	}
	return s
}

// Run boots job.Kernel and returns to Linux.  An error means the lab
// could not run the job at all.
func (b *Board) Run(ctx context.Context, job Job) (Report, error) {
	return boot.Run(ctx, b, job)
}

// Prepare stages the job's kernel and script and leaves the plug off:
// the board is a boot.Machine.  Start switches the plug on, and Stop
// power-cycles the board back into Linux.
func (b *Board) Prepare(ctx context.Context, job Job) (*boot.Boot, error) {
	c := b.Config
	switch {
	case job.BootArgs != "":
		c.BootArgs = job.BootArgs
	case job.NetRoot != "":
		c.BootArgs = NetRootArgs(job.NetRoot, job.RootSpec)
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
		return nil, err
	}
	if err := b.Stager.Clear(); err != nil {
		return nil, fmt.Errorf("clear staged files: %w", err)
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
		"ci.scr": uimage.Script(script, "nixy "+job.Nonce, time.Now()),
	})
	if err != nil {
		return nil, fmt.Errorf("stage files: %w", err)
	}
	if err := b.Power.Off(ctx); err != nil {
		return nil, err
	}
	cycled = true
	if err := b.settle(ctx); err != nil {
		return nil, err
	}
	return &boot.Boot{
		Console: b.Console,
		Input:   b.Input,
		Start:   b.Power.On,
		Stop:    b.bootLinux,
		Timeout: c.JobTimeout,
		Linger:  c.Linger,
		Judge:   console.NewClassifier(console.Rules{Nonce: job.Nonce, Pass: c.Pass, Fail: c.Fail}),
	}, nil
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
		if err := b.Power.Off(ctx); err != nil {
			return false, "", err
		}
		if err := b.settle(ctx); err != nil {
			return false, "", err
		}
		// The board starts talking before the plug's controller
		// returns: Watch reads while the plug is switched on.
		w, err := boot.Watch(ctx, b.Console, func() error { return b.Power.On(ctx) }, nil, b.Config.LinuxTimeout,
			func(l console.Line) bool { return re.MatchString(l.Text) }, nil)
		if err != nil {
			return false, "", err
		}
		if w.Done {
			return true, "", nil
		}
	}
	return false, fmt.Sprintf("no %q from Linux within %v in %d power cycles", re.String(), b.Config.LinuxTimeout, tries), nil
}

// settle waits for the board to be off, and drops what the UART kept.
func (b *Board) settle(ctx context.Context) error {
	if err := sleep(ctx, b.Config.OffTime); err != nil {
		return err
	}
	if err := b.Console.Discard(); err != nil {
		return fmt.Errorf("discard console input: %w", err)
	}
	return nil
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
