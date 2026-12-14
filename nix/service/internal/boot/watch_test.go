package boot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/console"
)

// pipe is a console that the test writes to.
type pipe struct {
	mu   sync.Mutex
	buf  []byte
	fail error
}

func (p *pipe) say(s string) {
	p.mu.Lock()
	p.buf = append(p.buf, s...)
	p.mu.Unlock()
}

// end makes the console fail with err once what it holds is read.
func (p *pipe) end(err error) {
	p.mu.Lock()
	p.fail = err
	p.mu.Unlock()
}

func (p *pipe) ReadTimeout(b []byte, d time.Duration) (int, error) {
	end := time.Now().Add(d)
	for {
		p.mu.Lock()
		n, err := copy(b, p.buf), p.fail
		p.buf = p.buf[n:]
		p.mu.Unlock()
		if n > 0 || err != nil {
			return n, err
		}
		if time.Now().After(end) {
			return 0, os.ErrDeadlineExceeded
		}
		time.Sleep(time.Millisecond)
	}
}

func lines(w Watched) string {
	var s []string
	for _, l := range w.Lines {
		s = append(s, l.Text)
	}
	return strings.Join(s, "|")
}

func TestWatchReadsBeforeStart(t *testing.T) {
	// The machine prints while start runs; nothing may be lost.
	p := &pipe{}
	var raw bytes.Buffer
	w, err := Watch(t.Context(), p, func() error {
		p.say("OpenSBI\r\nkernel\r\n")
		time.Sleep(20 * time.Millisecond)
		return nil
	}, &raw, 5*time.Second, func(l console.Line) bool { return l.Text == "kernel" }, nil)
	if err != nil || !w.Done {
		t.Fatalf("Watch = %+v, %v", w, err)
	}
	if got := lines(w); got != "OpenSBI|kernel" {
		t.Errorf("lines %q", got)
	}
	if raw.String() != "OpenSBI\r\nkernel\r\n" {
		t.Errorf("raw %q", raw.String())
	}
}

func TestWatchTimesOut(t *testing.T) {
	p := &pipe{}
	t0 := time.Now()
	w, err := Watch(t.Context(), p, func() error { p.say("a\nb"); return nil }, nil, 200*time.Millisecond,
		func(console.Line) bool { return false }, nil)
	if err != nil || w.Done {
		t.Fatalf("Watch = %+v, %v", w, err)
	}
	if d := time.Since(t0); d < 200*time.Millisecond || d > 2*time.Second {
		t.Errorf("took %v", d)
	}
	// the prompt, which has no newline, is a line once the console is idle
	if got := lines(w); got != "a|b" {
		t.Errorf("lines %q", got)
	}
}

func TestWatchTick(t *testing.T) {
	// a verdict that lingers ends the watch without another line
	p := &pipe{}
	w, err := Watch(t.Context(), p, func() error { p.say("pass\n"); return nil }, nil, 5*time.Second,
		func(console.Line) bool { return false }, func(at time.Duration) bool { return at > 100*time.Millisecond })
	if err != nil || !w.Done || w.Elapsed > 2*time.Second {
		t.Fatalf("Watch = %+v, %v", w, err)
	}
}

func TestWatchErrors(t *testing.T) {
	boom := errors.New("boom")
	p := &pipe{}
	if _, err := Watch(t.Context(), p, func() error { return boom }, nil, time.Second, nil, nil); !errors.Is(err, boom) {
		t.Errorf("start error: %v", err)
	}
	p = &pipe{fail: errors.New("unplugged")}
	_, err := Watch(t.Context(), p, func() error { return nil }, nil, time.Second, func(console.Line) bool { return false }, nil)
	if err == nil || !strings.Contains(err.Error(), "console: unplugged") {
		t.Errorf("console error: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Watch(ctx, &pipe{}, func() error { return nil }, nil, time.Minute, func(console.Line) bool { return false }, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestWatchKeepsTheLatestLines(t *testing.T) {
	p := &pipe{}
	var sb strings.Builder
	for range MaxLines + 10 {
		sb.WriteString("x\n")
	}
	w, err := Watch(t.Context(), p, func() error { p.say(sb.String() + "end\n"); return nil }, nil, 5*time.Second,
		func(l console.Line) bool { return l.Text == "end" }, nil)
	if err != nil || !w.Done || len(w.Lines) > MaxLines || w.Lines[len(w.Lines)-1].Text != "end" {
		t.Fatalf("Watch: %d lines, done %v, %v", len(w.Lines), w.Done, err)
	}
}

// trickle is a console that hands out one byte at a time.
type trickle struct{ *pipe }

func (t trickle) ReadTimeout(b []byte, d time.Duration) (int, error) {
	return t.pipe.ReadTimeout(b[:1], d)
}

// stallWriter is a raw log that is slow to write.
type stallWriter struct{ d time.Duration }

func (w stallWriter) Write(b []byte) (int, error) {
	time.Sleep(w.d)
	return len(b), nil
}

// The watch ends with the verdict even if the machine talks faster than
// the watch reads: the reader must not wait for a reader who has left.
func TestWatchEndsWhileTheConsoleIsFlooding(t *testing.T) {
	p := &pipe{}
	finished := make(chan error, 1)
	go func() {
		_, err := Watch(t.Context(), trickle{p}, func() error {
			p.say("verdict\r\n" + strings.Repeat("x", 3000))
			return nil
		}, stallWriter{50 * time.Millisecond}, time.Second,
			func(l console.Line) bool { return strings.Contains(l.Text, "verdict") }, nil)
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch hung at its end")
	}
}

func TestWatchEndsWhenTheConsoleCloses(t *testing.T) {
	// an emulator that exits closes the console; what it printed last is a line
	p := &pipe{}
	w, err := Watch(t.Context(), p, func() error { p.say("Plan 9\r\nhalted"); p.end(io.EOF); return nil }, nil, time.Minute,
		func(console.Line) bool { return false }, nil)
	if err != nil || w.Done || !w.Closed || w.Elapsed > 2*time.Second {
		t.Fatalf("Watch = %+v, %v", w, err)
	}
	if got := lines(w); got != "Plan 9|halted" {
		t.Errorf("lines %q", got)
	}
}

func TestWatchReadsWhileStartRuns(t *testing.T) {
	// A style that takes seconds to start a machine must not leave
	// what it prints unread: start does not return until the watch
	// has seen the last line.
	p := &pipe{}
	seen := make(chan struct{})
	var once sync.Once
	w, err := Watch(t.Context(), p, func() error {
		p.say("OpenSBI\r\nkernel\r\n")
		select {
		case <-seen:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("the watch did not read while start ran")
		}
	}, nil, 10*time.Second, func(l console.Line) bool {
		if l.Text == "kernel" {
			once.Do(func() { close(seen) })
		}
		return false
	}, func(time.Duration) bool {
		select {
		case <-seen:
			return true
		default:
			return false
		}
	})
	if err != nil || !w.Done {
		t.Fatalf("Watch = %+v, %v", w, err)
	}
}

func TestWatchWaitsForStartAndReturnsItsError(t *testing.T) {
	// The verdict can come before start has finished, and start can
	// still fail; the machine must not be touched until it has ended.
	p := &pipe{}
	var ended bool
	boom := errors.New("boom")
	w, err := Watch(t.Context(), p, func() error {
		p.say("kernel\r\n")
		time.Sleep(300 * time.Millisecond)
		ended = true
		return boom
	}, nil, 10*time.Second, func(l console.Line) bool { return l.Text == "kernel" }, nil)
	if !ended {
		t.Error("Watch returned while start ran")
	}
	if err != boom || !w.Done {
		t.Errorf("Watch = %+v, %v", w, err)
	}
}

func TestWatchEndsAtOnceWhenStartFails(t *testing.T) {
	t0 := time.Now()
	_, err := Watch(t.Context(), &pipe{}, func() error { return errors.New("no power") }, nil, time.Minute,
		func(console.Line) bool { return false }, nil)
	if err == nil || err.Error() != "no power" || time.Since(t0) > 5*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(t0))
	}
}
