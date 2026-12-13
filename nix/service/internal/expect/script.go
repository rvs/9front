package expect

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// A TB is where a console's failures go.  *testing.T is one: the
// tests of the kernel fail at the line that waited in vain.
type TB interface {
	Helper()
	Fatal(args ...any)
}

// C is a script's console, for the tests of the kernel and of the
// card.  Its methods end the script at the first failure, as
// testing.T's FailNow does, so scripts read as the CI's expect scripts
// did.
type C struct {
	s  *Session
	tb TB
}

// NewC returns the console of s for a test.
func NewC(tb TB, s *Session) *C { return &C{s: s, tb: tb} }

// A recorder is the TB of Script: it keeps the failure.
type recorder struct{ err error }

func (r *recorder) Helper() {}

func (r *recorder) Fatal(args ...any) {
	if err, ok := args[0].(error); ok && len(args) == 1 {
		r.err = err
	} else {
		r.err = errors.New(fmt.Sprint(args...))
	}
	runtime.Goexit()
}

// Script runs f on s's console and returns why it failed, if it did.
func Script(s *Session, f func(c *C)) error {
	r := &recorder{}
	c := NewC(r, s)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(c)
	}()
	<-done
	return r.err
}

// Fatalf fails the script and ends it.
func (c *C) Fatalf(format string, args ...any) {
	c.tb.Helper()
	c.tb.Fatal(fmt.Errorf(format, args...))
}

func (c *C) check(err error) {
	if err != nil {
		c.tb.Helper()
		c.tb.Fatal(err)
	}
}

// SetTimeout bounds each of the following waits by d, as expect's set
// timeout does.
func (c *C) SetTimeout(d time.Duration) { c.s.Timeout = d }

// Want waits for s and returns what came before it.  A panic fails the
// script, unless s is that panic.
func (c *C) Want(s string) string {
	c.tb.Helper()
	before, err := c.s.Want(s)
	c.check(err)
	return before
}

// WantNot waits for s; not must not be printed before it.
func (c *C) WantNot(not, s string) {
	c.tb.Helper()
	c.check(c.s.WantNot(not, s))
}

// Send types s.
func (c *C) Send(s string) {
	c.tb.Helper()
	c.check(c.s.Send(s))
}

// WantRe is Want for the first match of re.
func (c *C) WantRe(re *regexp.Regexp) string {
	c.tb.Helper()
	before, err := c.s.WantRe(re)
	c.check(err)
	return before
}

// bootprompt is the bootargs prompt.  A hart that prints at the same
// time can put a line of its own inside it.
var bootprompt = regexp.MustCompile(`bootargs(?s:.{0,80}?) is \(`)

// RC answers the bootargs prompt with the ramdisk shell.
func (c *C) RC() {
	c.tb.Helper()
	c.WantRe(bootprompt)
	c.Send("!rc\r")
	c.Want("% ")
}

// Run runs an rc command in the shell and returns its output.  The
// echoed command ends in E^ND, the output in END.
func (c *C) Run(cmd string) string {
	c.tb.Helper()
	c.Send(cmd + "; echo E^ND\r")
	c.Want("E^ND")
	o := c.Want("END")
	c.Want("% ")
	return o
}

// Has runs cmd; each of want must be in its output.
func (c *C) Has(cmd string, want ...string) {
	c.tb.Helper()
	o := c.Run(cmd)
	for _, s := range want {
		if !strings.Contains(o, s) {
			c.Fatalf("%q lacks %q", cmd, s)
		}
	}
}

// Lacks runs cmd; none of bad may be in its output.
func (c *C) Lacks(cmd string, bad ...string) {
	c.tb.Helper()
	o := c.Run(cmd)
	for _, s := range bad {
		if strings.Contains(o, s) {
			c.Fatalf("%q has %q", cmd, s)
		}
	}
}
