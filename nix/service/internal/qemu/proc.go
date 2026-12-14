package qemu

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// A Proc is a machine's process.  Its console is its standard input
// and output, plain pipes: with -serial stdio qemu takes the bytes as
// they come.  It is made before it runs, so that the console can be
// read from the first byte.
type Proc struct {
	cmd     *exec.Cmd
	stderr  *tail
	in, out *os.File // the console, ours
	inR     *os.File // the process's ends, ours until it runs
	outW    *os.File
	started bool
	closed  sync.Once
	done    chan struct{}
	err     error // how it ended; valid once done is closed
}

// NewProc makes the process of argv.  It is killed when ctx is done or
// on Close.
func NewProc(ctx context.Context, argv []string) (*Proc, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	p := &Proc{stderr: &tail{max: 64 << 10}, in: inW, out: outR, inR: inR, outW: outW, done: make(chan struct{})}
	p.cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = inR, outW, p.stderr
	p.cmd.SysProcAttr = procattr()
	return p, nil
}

// Start runs the process.
func (p *Proc) Start() error {
	if p.started {
		return errors.New("qemu: started twice")
	}
	err := p.cmd.Start()
	p.inR.Close()
	p.outW.Close()
	if err != nil {
		return err
	}
	p.started = true
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	return nil
}

// ReadTimeout reads what the console has printed, waiting at most d.  It
// returns io.EOF when the process has gone and all of it was read; how
// it ended is known by then.
func (p *Proc) ReadTimeout(b []byte, d time.Duration) (int, error) {
	if err := p.out.SetReadDeadline(time.Now().Add(d)); err != nil {
		return 0, err
	}
	n, err := p.out.Read(b)
	if err == io.EOF {
		select {
		case <-p.done:
		case <-time.After(exitWait):
		}
	}
	return n, err
}

// exitWait is how long a closed console waits for the process to end.
const exitWait = 5 * time.Second

// Write types at the console.
func (p *Proc) Write(b []byte) (int, error) { return p.in.Write(b) }

// Stderr is what qemu said on its own account, the end of it.
func (p *Proc) Stderr() string { return p.stderr.String() }

// Exited reports whether the process has ended of its own accord, and
// how.
func (p *Proc) Exited() (bool, error) {
	select {
	case <-p.done:
		return true, p.err
	default:
		return false, nil
	}
}

// Close kills the process, if it runs, waits for it and closes the
// console.  It can be called again.
func (p *Proc) Close() {
	p.closed.Do(func() {
		if p.started {
			p.cmd.Process.Kill()
			<-p.done
		} else {
			p.inR.Close()
			p.outW.Close()
		}
		p.in.Close()
		p.out.Close()
	})
}
