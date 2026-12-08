package expect

import (
	"bufio"
	"io"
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
