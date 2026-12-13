package expect

import (
	"bufio"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

// shell is a fake console: it prints boot, then echoes each line typed
// and answers it with reply(line) and a prompt.
func shell(t *testing.T, boot string, reply func(string) string) *Session {
	or, ow := io.Pipe()
	ir, iw := io.Pipe()
	go func() {
		defer ow.Close()
		io.WriteString(ow, boot)
		in := bufio.NewReader(ir)
		for {
			line, err := in.ReadString('\r')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\r")
			io.WriteString(ow, line+"\r\n"+reply(line)+"% ")
		}
	}()
	s := New(or, iw)
	s.Timeout = time.Second
	t.Cleanup(func() { s.Close(); ir.Close() })
	return s
}

func answer(line string) string {
	switch {
	case line == "!rc":
		return ""
	case strings.HasPrefix(line, "cat /dev/cputype;"):
		return "riscv64 1000\r\nEND\r\n"
	}
	return "END\r\n"
}

// Another hart's print can land inside the prompt.
func TestRCToleratesALineInsideThePrompt(t *testing.T) {
	s := shell(t, "meminit done\r\nbootargstm 0x932372 cm 0x19579e\r\n is (tcp, tls, il, local!device)[]\r\n", answer)
	if err := Script(s, func(c *C) { c.RC() }); err != nil {
		t.Fatal(err)
	}
}

func TestScriptPasses(t *testing.T) {
	s := shell(t, "maxion: Sv48 active\r\nbootargs is (tcp)[]\r\n", answer)
	var out string
	err := Script(s, func(c *C) {
		c.Want("Sv48")
		c.RC()
		out = c.Run("cat /dev/cputype")
		c.Has("cat /dev/cputype", "riscv64", "1000")
		c.Lacks("cat /dev/cputype", "amd64")
	})
	if err != nil || out != "\r\nriscv64 1000\r\n" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestScriptStopsAtTheFirstFailure(t *testing.T) {
	for _, tt := range []struct {
		name string
		f    func(*C)
		err  string
	}{
		{"has", func(c *C) { c.RC(); c.Has("cat /dev/cputype", "amd64") }, `"cat /dev/cputype" lacks "amd64"`},
		{"lacks", func(c *C) { c.RC(); c.Lacks("cat /dev/cputype", "1000") }, `"cat /dev/cputype" has "1000"`},
		{"wantnot", func(c *C) { c.WantNot("Sv48", "bootargs is") }, `"Sv48" before "bootargs is"`},
		{"fatalf", func(c *C) { c.Fatalf("no %s", "luck") }, "no luck"},
		{"timeout", func(c *C) { c.SetTimeout(50 * time.Millisecond); c.Want("never") }, `timeout waiting for "never"`},
	} {
		s := shell(t, "maxion: Sv48 active\r\nbootargs is (tcp)[]\r\n", answer)
		after := false
		err := Script(s, func(c *C) {
			tt.f(c)
			after = true
		})
		if err == nil || err.Error() != tt.err || after {
			t.Errorf("%s: %v, ran on: %v", tt.name, err, after)
		}
	}
}

// fakeT is a test that records what fails it, ending the goroutine at
// the first failure as testing.T does.
type fakeT struct {
	helpers int
	failed  string
}

func (f *fakeT) Helper() { f.helpers++ }

func (f *fakeT) Fatal(args ...any) {
	f.failed = fmt.Sprint(args...)
	runtime.Goexit()
}

func TestNewC(t *testing.T) {
	s := shell(t, "maxion: Sv48 active\r\nbootargs is (tcp)[]\r\n", answer)
	f := &fakeT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c := NewC(f, s)
		c.RC()
		c.Has("cat /dev/cputype", "riscv64")
		c.Has("cat /dev/cputype", "amd64")
		t.Error("ran on after a failure")
	}()
	<-done
	if f.failed != `"cat /dev/cputype" lacks "amd64"` {
		t.Errorf("failed with %q", f.failed)
	}
	if f.helpers == 0 {
		t.Error("the console's methods did not mark themselves helpers")
	}
}
