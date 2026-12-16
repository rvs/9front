package etsoc1

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"nixy/internal/boot"
	"nixy/internal/console"
	"nixy/internal/serial"
)

// A Target is the card as a boot.Machine.  A job's kernel is booted with
// the target's firmware, on a device tree that the layout makes, by
// et-maxion on the card's host; the console is the Maxion's UART, here.
// A kernel that is an ELF image is booted alone instead (Bare).  The
// card is taken for one boot: it must be free, the console is opened
// exclusively, and the Maxion is stopped when the boot is over.
type Target struct {
	Card
	Firmware []byte // OpenSBI fw_jump.bin linked at FirmwareAddr; not for an ELF image
	DTB      []byte // the device tree; made from Layout if empty
	Layout   Layout // a job's BootArgs replace the layout's
	// Out is the directory for the logs of a boot: console.log, sp.log,
	// et-maxion.log and the device tree's source.  None are kept if it
	// is empty.
	Out string

	// What the console must show for the kernel to pass or to fail; a
	// job's replace them.  The default is bootrc's prompt, which the
	// kernel prints once it runs from its RAM disk, and a panic.
	Pass, Fail []*regexp.Regexp
	Linger     time.Duration // reading after the verdict; one second if zero
}

var (
	defaultPass = []*regexp.Regexp{regexp.MustCompile(`bootargs is`)}
	defaultFail = []*regexp.Regexp{regexp.MustCompile(`panic: `)}
)

// BootTimeout is how long a boot has to reach its verdict, unless the job
// or the card says.
const BootTimeout = 2 * time.Minute

// Alone is the image that kernel is if it is an ELF image, booted by
// itself, and nil if it is not.  It refuses one that the target cannot
// boot so: one linked where 9front's kernel goes, such as 9maxion.elf,
// which would start with no OpenSBI, and a target whose keys are for
// 9front's device tree, which an image alone has none of.
func (t *Target) Alone(kernel []byte) (*Bare, error) {
	if !IsELF(kernel) {
		return nil, nil
	}
	bare, err := Flatten(kernel)
	if err != nil {
		return nil, err
	}
	if bare.Base == KernelAddr {
		return nil, fmt.Errorf("etsoc1: the ELF image is linked at %#x, where 9front's kernel goes: boot the flat 9maxion, not its .elf", KernelAddr)
	}
	var keys []string
	if t.DTB != nil {
		keys = append(keys, "dtb")
	}
	if t.Layout.All {
		keys = append(keys, "all")
	}
	if t.Layout.BootArgs != "" {
		keys = append(keys, "boot_args")
	}
	if keys != nil {
		return nil, fmt.Errorf("etsoc1: an ELF image is booted alone, with no device tree, so %s cannot be set", strings.Join(keys, ", "))
	}
	return bare, nil
}

// Prepare takes the card for the job: it must be free, its console is
// opened and what the service processor prints is logged, and the images
// are made.  et-maxion has not run, and the cores are as they were.
func (t *Target) Prepare(ctx context.Context, job boot.Job) (b *boot.Boot, err error) {
	if len(job.Kernel) == 0 {
		return nil, errors.New("etsoc1: no kernel to boot")
	}
	if IsELF(job.Kernel) && job.BootArgs != "" {
		return nil, errors.New("etsoc1: an ELF image is booted alone, with no command line")
	}
	bare, err := t.Alone(job.Kernel)
	if err != nil {
		return nil, err
	}
	if bare == nil && len(t.Firmware) == 0 {
		return nil, errors.New("etsoc1: the target has no firmware, which a kernel that is not an ELF image needs")
	}
	if err := t.Free(ctx); err != nil {
		return nil, err
	}
	if t.Out != "" {
		if err := os.MkdirAll(t.Out, 0o755); err != nil {
			return nil, err
		}
	}
	var st staging
	if bare != nil {
		st = bare.staging(t.Layout.Harts)
	} else {
		im := Images{Firmware: t.Firmware, Kernel: job.Kernel, DTB: t.DTB}
		if im.DTB == nil {
			if im.DTB, err = t.tree(ctx, job); err != nil {
				return nil, err
			}
		}
		if st, err = im.staging(); err != nil {
			return nil, err
		}
	}
	var undo []func()
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				undo[i]()
			}
		}
	}()
	baud := t.Baud
	if baud == 0 {
		baud = 115200
	}
	con, err := serial.Dial(t.Console, baud, true, t.SSH)
	if err != nil {
		return nil, err
	}
	undo = append(undo, func() { con.Close() })
	if t.SP != "" && t.Out != "" {
		stop, err := logPort(t.SP, baud, t.SSH, filepath.Join(t.Out, "sp.log"))
		if err != nil {
			return nil, err
		}
		undo = append(undo, stop)
	}
	var elog io.Writer = io.Discard
	var clog io.Writer
	if t.Out != "" {
		f, err := os.Create(filepath.Join(t.Out, "et-maxion.log"))
		if err != nil {
			return nil, err
		}
		elog = f
		undo = append(undo, func() { f.Close() })
		c, err := os.Create(filepath.Join(t.Out, "console.log"))
		if err != nil {
			return nil, err
		}
		clog = c
		undo = append(undo, func() { c.Close() })
	}
	con.Discard()

	timeout := job.Timeout
	if timeout == 0 {
		timeout = t.Timeout
	}
	if timeout == 0 {
		timeout = BootTimeout
	}
	linger := t.Linger
	if linger == 0 {
		linger = time.Second
	}
	rules := console.Rules{Nonce: job.Nonce, Pass: boot.Markers(job.Pass, t.Pass, defaultPass), Fail: boot.Markers(job.Fail, t.Fail, defaultFail)}
	return &boot.Boot{
		Console: con,
		Input:   slowWriter{con, t.TypeDelay},
		Start:   func(ctx context.Context) error { return t.boot(ctx, st, elog) },
		Stop: func(ctx context.Context) (bool, string, error) {
			if t.Keep {
				return true, "", nil
			}
			if err := t.Stop(ctx); err != nil {
				err = fmt.Errorf("etsoc1: stopping the Maxion: %w", err)
				return false, err.Error(), err
			}
			return true, "", nil
		},
		Close: func() {
			for i := len(undo) - 1; i >= 0; i-- {
				undo[i]()
			}
		},
		Log:     clog,
		Timeout: timeout,
		Linger:  linger,
		Judge:   console.NewDirect(rules),
	}, nil
}

// tree makes the device tree of the job's boot from the layout.
func (t *Target) tree(ctx context.Context, job boot.Job) ([]byte, error) {
	l := t.Layout
	if job.BootArgs != "" {
		l.BootArgs = job.BootArgs
	}
	if t.Out != "" {
		src, err := l.DTS()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(t.Out, "maxion.dts"), []byte(src), 0o644); err != nil {
			return nil, err
		}
	}
	return l.DTB(ctx)
}

// Recover puts the cores back into reset, if the card is free to be
// touched, and reports whether it is ready to boot.
func (t *Target) Recover(ctx context.Context) (bool, string) {
	if err := t.Free(ctx); err != nil {
		return false, err.Error()
	}
	if err := t.Stop(ctx); err != nil {
		return false, err.Error()
	}
	return true, ""
}
