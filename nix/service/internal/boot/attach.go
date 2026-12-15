package boot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// A Terminal is where a person sits: what they type, and where what the
// machine prints and what nixy says go.
type Terminal struct {
	In       io.Reader
	Out, Err io.Writer
}

// Escape is the byte that a person types to leave the console, ^].
const Escape = 0x1d

// Attach boots job on m and gives the console to the terminal: what the
// machine prints goes to tty.Out as it comes, and what is typed goes to
// the machine, until Escape is typed or the machine closes its console.
// Then the machine is stopped.  The terminal should be raw, so that
// keys reach the machine as they are typed.  A read of tty.In under
// way when the machine ends is left to finish, and what it reads is
// dropped.
func Attach(ctx context.Context, m Machine, job Job, tty Terminal) error {
	b, err := m.Prepare(ctx, job)
	if err != nil {
		return err
	}
	if b.Close != nil {
		defer b.Close()
	}
	if b.Input == nil {
		return errors.New("boot: the console of this machine cannot be typed at")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	printed := make(chan error, 1)
	go func() { printed <- copyConsole(ctx, tty.Out, b.Console) }()
	if err := b.Start(ctx); err != nil {
		return err
	}
	typed := make(chan error, 1)
	go func() { typed <- copyTyped(b.Input, tty.In) }()
	select {
	case err = <-printed:
	case err = <-typed:
	case <-ctx.Done():
		err = ctx.Err()
	}
	cancel()
	if _, _, serr := b.Stop(context.WithoutCancel(ctx)); err == nil {
		err = serr
	}
	return err
}

// copyConsole copies what the machine prints until ctx is done or the
// console closes.
func copyConsole(ctx context.Context, w io.Writer, c Console) error {
	buf := make([]byte, 4096)
	for ctx.Err() == nil {
		n, err := c.ReadTimeout(buf, 100*time.Millisecond)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		switch {
		case err == nil, errors.Is(err, os.ErrDeadlineExceeded):
		case err == io.EOF:
			return nil
		default:
			return err
		}
	}
	return nil
}

// copyTyped copies what is typed up to Escape.
func copyTyped(w io.Writer, r io.Reader) error {
	buf := make([]byte, 256)
	for {
		n, err := r.Read(buf)
		if i := bytes.IndexByte(buf[:n], Escape); i >= 0 {
			_, werr := w.Write(buf[:i])
			return werr
		}
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
