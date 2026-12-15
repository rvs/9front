package boot

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"nixy/internal/expect"
)

// reader is a console as an io.Reader, which ends when it is stopped.
type reader struct {
	c    Console
	done chan struct{}
	once sync.Once
}

func (r *reader) Read(b []byte) (int, error) {
	for {
		select {
		case <-r.done:
			return 0, io.EOF
		default:
		}
		n, err := r.c.ReadTimeout(b, 50*time.Millisecond)
		if n > 0 || err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return n, err
		}
	}
}

func (r *reader) stop() { r.once.Do(func() { close(r.done) }) }

// Drive boots job on m and gives fn the console, as a session that types
// at it and waits for what it prints, the way a test does.  What the
// boot came to is for fn to say.  The machine starts while fn runs, since
// it prints as soon as it does, and stops when both are done; started
// waits for its start to end and returns its error, for an fn that
// would not blame the boot for what the machine did not do.  The wait
// of fn ends if the machine cannot start or ctx is done.  The session
// logs to the boot's Log, and waits for the boot's Timeout, if it has
// them.
//
// The error is the machine's: it could not run the job, or would not
// stop; failing that, fn's.  ok says whether the machine is at rest and
// can boot again.
func Drive(ctx context.Context, m Machine, job Job, fn func(s *expect.Session, started func() error) error) (ok bool, why string, err error) {
	b, err := m.Prepare(ctx, job)
	if err != nil {
		return false, "", err
	}
	if b.Close != nil {
		defer b.Close()
	}
	if b.Input == nil {
		return false, "", errors.New("boot: the console of this machine cannot be typed at")
	}
	r := &reader{c: b.Console, done: make(chan struct{})}
	defer r.stop()
	s := expect.New(r, b.Input)
	defer s.Close()
	s.Log = b.Log
	if b.Timeout != 0 {
		s.Timeout = b.Timeout
	}
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			r.stop()
		case <-finished:
		}
	}()
	var startErr error
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if startErr = b.Start(ctx); startErr != nil {
			r.stop()
		}
	}()
	started := func() error {
		<-ended
		return startErr
	}
	ferr := fn(s, started)
	if err := started(); err != nil {
		return false, "", err
	}
	ok, why, err = b.Stop(context.WithoutCancel(ctx))
	if err == nil {
		err = ferr
	}
	return ok, why, err
}
