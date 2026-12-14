package boot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/expect"
)

// typist is a machine that Drive can type at: it prints boot when
// started, and what is typed to it comes back with a prompt after.
type typist struct {
	fake
	boot     string
	noInput  bool
	startFor time.Duration // how long Start takes
	mu2      sync.Mutex
	typed    []string
}

func (t *typist) Prepare(ctx context.Context, job Job) (*Boot, error) {
	b, err := t.fake.Prepare(ctx, job)
	if err != nil {
		return nil, err
	}
	start := b.Start
	b.Start = func(ctx context.Context) error {
		time.Sleep(t.startFor)
		if err := start(ctx); err != nil {
			return err
		}
		t.pipe.say(t.boot)
		return nil
	}
	if !t.noInput {
		b.Input = writerFunc(func(p []byte) (int, error) {
			t.mu2.Lock()
			t.typed = append(t.typed, string(p))
			t.mu2.Unlock()
			t.pipe.say(string(p) + "\r\n% ")
			return len(p), nil
		})
	}
	b.Close = func() { t.call("close") }
	return b, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func newTypist() *typist {
	return &typist{
		fake: fake{stopOK: true, timeout: time.Minute, onStart: func(*pipe) {}},
		boot: "OpenSBI v1\r\nbootargs is ",
	}
}

func TestDriveTypesAtTheConsole(t *testing.T) {
	m := newTypist()
	var got []string
	ok, why, err := Drive(t.Context(), m, Job{Kernel: []byte("k")}, func(s *expect.Session, started func() error) error {
		for _, want := range []string{"OpenSBI v", "bootargs is "} {
			if _, err := s.Want(want); err != nil {
				return err
			}
		}
		s.Send("!rc")
		_, err := s.Want("% ")
		got = m.typed
		return err
	})
	if err != nil || !ok || why != "" {
		t.Fatalf("Drive = %v, %q, %v", ok, why, err)
	}
	if strings.Join(got, "|") != "!rc" {
		t.Errorf("typed %q", got)
	}
	// the machine ran while the test did, and was stopped before its console went
	if c := m.got(); c != "prepare start stop close" {
		t.Errorf("calls %q", c)
	}
}

func TestDriveReportsAMachineThatWillNotStop(t *testing.T) {
	m := newTypist()
	m.stopOK, m.stopWhy, m.stopErr = false, "relay stuck", errors.New("stop: relay stuck")
	ok, why, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error { s.Want("bootargs is "); return nil })
	if ok || why != "relay stuck" || err == nil {
		t.Errorf("Drive = %v, %q, %v", ok, why, err)
	}
}

func TestDriveEndsTheTestsWaitWhenTheMachineCannotStart(t *testing.T) {
	m := newTypist()
	m.startErr = errors.New("et-maxion: status=5")
	m.startFor = 50 * time.Millisecond
	t0 := time.Now()
	var waited, blame error
	_, _, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error {
		s.Timeout = time.Minute
		_, waited = s.Want("OpenSBI v")
		blame = started()
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "status=5") {
		t.Errorf("err = %v", err)
	}
	if blame != m.startErr {
		t.Errorf("started = %v", blame)
	}
	if waited == nil || time.Since(t0) > 10*time.Second {
		t.Errorf("the test waited %v: %v", time.Since(t0), waited)
	}
	// a machine that did not start is not stopped, but is closed
	if c := m.got(); c != "prepare start close" {
		t.Errorf("calls %q", c)
	}
}

func TestDriveEndsWhenCtxIsDone(t *testing.T) {
	m := newTypist()
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	t0 := time.Now()
	var waited error
	ok, _, err := Drive(ctx, m, Job{}, func(s *expect.Session, started func() error) error {
		s.Timeout = time.Minute
		_, waited = s.Want("never printed")
		return nil
	})
	if waited == nil || time.Since(t0) > 10*time.Second {
		t.Errorf("the test waited %v: %v", time.Since(t0), waited)
	}
	// the machine is stopped, though the job was cancelled
	if err != nil || !ok || m.got() != "prepare start stop close" {
		t.Errorf("Drive = %v, %v; calls %q", ok, err, m.got())
	}
}

func TestDriveNeedsAConsoleToType(t *testing.T) {
	m := newTypist()
	m.noInput = true
	_, _, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error { t.Error("ran"); return nil })
	if err == nil || !strings.Contains(err.Error(), "cannot be typed at") {
		t.Errorf("err = %v", err)
	}
	if c := m.got(); c != "prepare close" {
		t.Errorf("calls %q", c)
	}
	m = newTypist()
	m.prepErr = errors.New("busy")
	if _, _, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error { t.Error("ran"); return nil }); err != m.prepErr {
		t.Errorf("err = %v", err)
	}
}

func TestDriveReturnsTheTestsError(t *testing.T) {
	m := newTypist()
	mine := errors.New("cannot write the log")
	ok, _, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error { return mine })
	// the machine is stopped all the same, and what it did is told first
	if err != mine || !ok || m.got() != "prepare start stop close" {
		t.Errorf("Drive = %v, %v; calls %q", ok, err, m.got())
	}
	m = newTypist()
	m.stopOK, m.stopErr = false, errors.New("relay stuck")
	if _, _, err := Drive(t.Context(), m, Job{}, func(s *expect.Session, started func() error) error { return mine }); err != m.stopErr {
		t.Errorf("err = %v", err)
	}
}
