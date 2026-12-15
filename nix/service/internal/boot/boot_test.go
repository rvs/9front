package boot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"nixy/internal/console"
)

// fake is a machine whose console is a pipe, and which says what the
// engine did to it.
type fake struct {
	mu       sync.Mutex
	calls    []string
	pipe     *pipe
	onStart  func(*pipe)
	prepErr  error
	startErr error
	stopOK   bool
	stopWhy  string
	stopErr  error
	timeout  time.Duration
	linger   time.Duration
	judge    console.Judge
	input    io.Writer
}

func (f *fake) call(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fake) got() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, " ")
}

func (f *fake) Prepare(ctx context.Context, job Job) (*Boot, error) {
	f.call("prepare")
	if f.prepErr != nil {
		return nil, f.prepErr
	}
	f.pipe = &pipe{}
	return &Boot{
		Console: f.pipe,
		Start: func(context.Context) error {
			f.call("start")
			if f.startErr != nil {
				return f.startErr
			}
			f.onStart(f.pipe)
			return nil
		},
		Stop: func(context.Context) (bool, string, error) {
			f.call("stop")
			return f.stopOK, f.stopWhy, f.stopErr
		},
		Close:   func() { f.call("close") },
		Input:   f.input,
		Timeout: f.timeout,
		Linger:  f.linger,
		Judge:   f.judge,
	}, nil
}

func (f *fake) Recover(context.Context) (bool, string) { return true, "" }

func markers(pass, fail string) ([]*regexp.Regexp, []*regexp.Regexp) {
	return []*regexp.Regexp{regexp.MustCompile(pass)}, []*regexp.Regexp{regexp.MustCompile(fail)}
}

func TestRunPasses(t *testing.T) {
	pass, fail := markers("bootargs is", "panic: ")
	f := &fake{timeout: 5 * time.Second, stopOK: true, onStart: func(p *pipe) { p.say("OpenSBI v1.7\r\nPlan 9\r\nbootargs is (tcp)\r\nmore\r\n") }}
	var raw bytes.Buffer
	r, err := Run(t.Context(), f, Job{Nonce: "n", Kernel: []byte("K"), Pass: pass, Fail: fail, RawLog: &raw})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || r.Stage != console.StageKernel || !r.Healthy {
		t.Errorf("report %+v", r)
	}
	if got := f.got(); got != "prepare start stop close" {
		t.Errorf("calls: %s", got)
	}
	if len(r.Lines) == 0 || !strings.Contains(raw.String(), "bootargs is") {
		t.Errorf("lines %v, raw %q", r.Lines, raw.String())
	}
	if r.Duration > time.Second {
		t.Errorf("duration %v is the whole watch, not the time to the verdict", r.Duration)
	}
}

func TestRunFailsOnAPanicAndLingersForTheDump(t *testing.T) {
	pass, fail := markers("bootargs is", "panic: ")
	f := &fake{timeout: 5 * time.Second, linger: 300 * time.Millisecond, stopOK: true, onStart: func(p *pipe) {
		p.say("Plan 9\r\npanic: bad thing\r\n")
		go func() { time.Sleep(100 * time.Millisecond); p.say("dump: pc=1234\r\n") }()
	}}
	r, err := Run(t.Context(), f, Job{Nonce: "n", Pass: pass, Fail: fail})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Fail {
		t.Fatalf("verdict %v (%s)", r.Verdict, r.Reason)
	}
	var text []string
	for _, l := range r.Lines {
		text = append(text, l.Text)
	}
	if !strings.Contains(strings.Join(text, "|"), "dump: pc=1234") {
		t.Errorf("lines %q lack the dump that followed the panic", text)
	}
}

func TestRunTimesOutAsASilentMachineIsALabFault(t *testing.T) {
	f := &fake{timeout: 200 * time.Millisecond, stopOK: true, onStart: func(*pipe) {}}
	r, err := Run(t.Context(), f, Job{Nonce: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Infra {
		t.Errorf("verdict %v (%s)", r.Verdict, r.Reason)
	}
}

func TestRunUsesTheMachinesJudge(t *testing.T) {
	// a judge that wants "ready" and calls anything else a lab fault
	pass, fail := markers("ready", "never")
	f := &fake{timeout: 200 * time.Millisecond, stopOK: true, onStart: func(p *pipe) { p.say("ready\r\n") },
		judge: console.NewClassifier(console.Rules{Nonce: "n", Pass: pass, Fail: fail})}
	r, err := Run(t.Context(), f, Job{Nonce: "n"})
	if err != nil {
		t.Fatal(err)
	}
	// the classifier believes markers only after U-Boot started the kernel
	if r.Verdict != console.Infra {
		t.Errorf("verdict %v at %v (%s)", r.Verdict, r.Stage, r.Reason)
	}
}

func TestRunReportsHealth(t *testing.T) {
	f := &fake{timeout: time.Second, stopOK: false, stopWhy: "no login from Linux", onStart: func(p *pipe) { p.say("panic: x\r\n") }}
	_, fail := markers("x", "panic: ")
	r, err := Run(t.Context(), f, Job{Nonce: "n", Fail: fail})
	if err != nil || r.Healthy || r.Health != "no login from Linux" {
		t.Errorf("report %+v, %v", r, err)
	}
	boom := errors.New("plug unreachable")
	f = &fake{timeout: time.Second, stopErr: boom, onStart: func(p *pipe) { p.say("panic: x\r\n") }}
	if r, err := Run(t.Context(), f, Job{Nonce: "n", Fail: fail}); !errors.Is(err, boom) || r.Verdict != console.Fail {
		t.Errorf("a stop that failed: %+v, %v", r, err)
	}
}

func TestRunErrors(t *testing.T) {
	boom := errors.New("boom")
	f := &fake{prepErr: boom}
	if _, err := Run(t.Context(), f, Job{}); !errors.Is(err, boom) || f.got() != "prepare" {
		t.Errorf("prepare: %v, calls %q", err, f.got())
	}
	// a machine that would not start is closed, not stopped
	f = &fake{timeout: time.Second, startErr: boom}
	if _, err := Run(t.Context(), f, Job{}); !errors.Is(err, boom) || f.got() != "prepare start close" {
		t.Errorf("start: %v, calls %q", err, f.got())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	f = &fake{timeout: time.Hour, onStart: func(*pipe) {}}
	t0 := time.Now()
	if _, err := Run(ctx, f, Job{}); !errors.Is(err, context.DeadlineExceeded) || f.got() != "prepare start close" || time.Since(t0) > time.Second {
		t.Errorf("cancel: %v, calls %q after %v", err, f.got(), time.Since(t0))
	}
}

func TestRunSaysWhenTheMachineStopped(t *testing.T) {
	pass, fail := markers("bootargs is", "panic: ")
	f := &fake{timeout: time.Minute, stopOK: true, onStart: func(p *pipe) { p.say("Plan 9\r\n"); p.end(io.EOF) }}
	r, err := Run(t.Context(), f, Job{Nonce: "n", Pass: pass, Fail: fail})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Fail || !strings.HasSuffix(r.Reason, "(the machine closed its console)") {
		t.Errorf("verdict %v (%s)", r.Verdict, r.Reason)
	}
}

func TestRunsMakesAMachineARunner(t *testing.T) {
	pass, fail := markers("bootargs is", "panic: ")
	f := &fake{timeout: 5 * time.Second, stopOK: true, onStart: func(p *pipe) { p.say("Plan 9\r\nbootargs is (tcp)\r\n") }}
	var r Runner = Runs(f)
	rep, err := r.Run(t.Context(), Job{Nonce: "n", Kernel: []byte("K"), Pass: pass, Fail: fail})
	if err != nil || rep.Verdict != console.Pass {
		t.Fatalf("report %+v, err %v", rep, err)
	}
	if ok, _ := r.Recover(t.Context()); !ok {
		t.Errorf("recover: not ok")
	}
	if got := f.got(); got != "prepare start stop close" {
		t.Errorf("calls: %s", got)
	}
}
