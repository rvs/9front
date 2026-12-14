package boot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"bvflab/internal/console"
)

// A Console is what a machine prints.  ReadTimeout reads what is
// available, waiting at most d, and returns os.ErrDeadlineExceeded when
// there is nothing.
type Console interface {
	ReadTimeout(p []byte, d time.Duration) (int, error)
}

// Watched is what Watch saw.
type Watched struct {
	Lines   []console.Line
	Done    bool          // the judge was satisfied before the time ran out
	Closed  bool          // the machine closed its console, which is how an emulator ends
	Elapsed time.Duration // from start to the end of the watch
}

// MaxLines is how many lines Watch keeps; the oldest half goes first.
const MaxLines = 20000

type rx struct {
	at   time.Duration
	data []byte
	err  error
}

// Watch reads con and feeds its lines to done until it returns true,
// timeout passes or the console closes, which it reports with io.EOF.
// The console is being read before start is called, and while it runs:
// a machine prints as soon as it runs, and a style may take seconds to
// start one.  Watch does not return before start has, and its error
// is Watch's.  tick, if not nil, is also polled between lines, so that
// a lingering verdict can end the watch.  Everything read goes to raw,
// if not nil.
func Watch(ctx context.Context, con Console, start func() error, raw io.Writer, timeout time.Duration,
	done func(console.Line) bool, tick func(time.Duration) bool) (w Watched, err error) {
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
			n, err := con.ReadTimeout(buf, 50*time.Millisecond)
			if n > 0 && !send(rx{at: time.Since(t0), data: append([]byte(nil), buf[:n]...)}) {
				return
			}
			if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				send(rx{at: time.Since(t0), err: err})
				return
			}
		}
	}()
	started := make(chan error, 1)
	starting := true
	go func() { started <- start() }()
	defer func() {
		close(stop)
		wg.Wait()
		if starting {
			if serr := <-started; err == nil {
				err = serr
			}
		}
	}()

	period := min(50*time.Millisecond, max(time.Millisecond, timeout/20))
	idle := 4 * period
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	var sp console.Splitter
	last := time.Duration(0)
	emit := func(l console.Line) {
		if len(w.Lines) >= MaxLines {
			w.Lines = append(w.Lines[:0], w.Lines[MaxLines/2:]...)
		}
		w.Lines = append(w.Lines, l)
		if !w.Done && done(l) {
			w.Done = true
		}
	}
	for !w.Done {
		select {
		case <-ctx.Done():
			return w, ctx.Err()
		case serr := <-started:
			starting = false
			if serr != nil {
				return w, serr
			}
		case c := <-ch:
			if errors.Is(c.err, io.EOF) {
				sp.Flush(c.at, emit)
				w.Closed, w.Elapsed = true, c.at
				return w, nil
			}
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
			if !w.Done && tick != nil && tick(now) {
				w.Done = true
			}
			if !w.Done && now >= timeout {
				w.Elapsed = now
				return w, nil
			}
		}
	}
	w.Elapsed = time.Since(t0)
	return w, nil
}
