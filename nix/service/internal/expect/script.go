package expect

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

// C is a script's console, for the tests of qemutest and of the card.
// Its methods end the script at the first failure, as testing.T's
// FailNow does, so scripts read as the CI's expect scripts did.
type C struct {
	s   *Session
	err error
}

// Script runs f on s's console and returns why it failed, if it did.
func Script(s *Session, f func(c *C)) error {
	c := &C{s: s}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(c)
	}()
	<-done
	return c.err
}

// Fatalf fails the script and ends it.
func (c *C) Fatalf(format string, args ...any) {
	c.err = fmt.Errorf(format, args...)
	runtime.Goexit()
}

func (c *C) check(err error) {
	if err != nil {
		c.err = err
		runtime.Goexit()
	}
}

// SetTimeout bounds each of the following waits by d, as expect's set
// timeout does.
func (c *C) SetTimeout(d time.Duration) { c.s.Timeout = d }

// Want waits for s and returns what came before it.  A panic fails the
// script, unless s is that panic.
func (c *C) Want(s string) string {
	before, err := c.s.Want(s)
	c.check(err)
	return before
}

// WantNot waits for s; not must not be printed before it.
func (c *C) WantNot(not, s string) {
	c.check(c.s.WantNot(not, s))
}

// Send types s.
func (c *C) Send(s string) { c.check(c.s.Send(s)) }

// RC answers the bootargs prompt with the ramdisk shell.
func (c *C) RC() {
	c.Want("bootargs is")
	c.Send("!rc\r")
	c.Want("% ")
}

// Run runs an rc command in the shell and returns its output.  The
// echoed command ends in E^ND, the output in END.
func (c *C) Run(cmd string) string {
	c.Send(cmd + "; echo E^ND\r")
	c.Want("E^ND")
	o := c.Want("END")
	c.Want("% ")
	return o
}

// Has runs cmd; each of want must be in its output.
func (c *C) Has(cmd string, want ...string) {
	o := c.Run(cmd)
	for _, s := range want {
		if !strings.Contains(o, s) {
			c.Fatalf("%q lacks %q", cmd, s)
		}
	}
}

// Lacks runs cmd; none of bad may be in its output.
func (c *C) Lacks(cmd string, bad ...string) {
	o := c.Run(cmd)
	for _, s := range bad {
		if strings.Contains(o, s) {
			c.Fatalf("%q has %q", cmd, s)
		}
	}
}
