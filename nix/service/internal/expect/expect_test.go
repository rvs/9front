package expect

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"
)

// console is a fake console: what the test writes to it is printed
// in the chunks given.
func session(t *testing.T, chunks ...string) (*Session, *bytes.Buffer) {
	r, w := io.Pipe()
	go func() {
		for _, c := range chunks {
			w.Write([]byte(c))
		}
		w.Close()
	}()
	var in bytes.Buffer
	s := New(r, &in)
	s.Timeout = 2 * time.Second
	t.Cleanup(s.Close)
	return s, &in
}

func TestWant(t *testing.T) {
	var log bytes.Buffer
	s, _ := session(t, "boot", "ing\r\nbootargs is (tcp, ", "local!device)[]\r\n% ")
	s.Log = &log
	if before, err := s.Want("bootargs is"); err != nil || before != "booting\r\n" {
		t.Errorf("%q %v", before, err)
	}
	if before, err := s.Want("% "); err != nil || before != " (tcp, local!device)[]\r\n" {
		t.Errorf("%q %v", before, err)
	}
	if log.String() != "booting\r\nbootargs is (tcp, local!device)[]\r\n% " {
		t.Errorf("log %q", log.String())
	}
}

func TestWantRe(t *testing.T) {
	s, _ := session(t, "boot", "ing\r\nbootargs", "tm 1 cm 2\r\n is (tcp)[]\r\n")
	re := regexp.MustCompile(`bootargs(?s:.*?) is \(`)
	if before, err := s.WantRe(re); err != nil || before != "booting\r\n" {
		t.Errorf("%q %v", before, err)
	}
	if before, err := s.Want("[]"); err != nil || before != "tcp)" {
		t.Errorf("%q %v", before, err)
	}
	s, _ = session(t, "panic: fault\r\nbootargs is (")
	_, err := s.WantRe(re)
	var e *Error
	if !errors.As(err, &e) || e.Reason != "unexpected" || e.Want != re.String() {
		t.Errorf("%v", err)
	}
}

func TestWantFails(t *testing.T) {
	for _, tt := range []struct {
		chunks []string
		want   string
		err    string
	}{
		{[]string{"a\r\npanic: fault\r\nmore"}, "bootargs is", `unexpected panic: fault`},
		{[]string{"cpu0: ", "panic: ", "no", " memory\n"}, "x", `unexpected panic: no memory`},
		{[]string{"one\r\nlast line\r\n"}, "x", `eof waiting for "x": last line`},
		// Whichever is printed first wins, however the reads split.
		{[]string{"panic: x\nfound"}, "found", "unexpected panic: x"},
		{[]string{"panic: x\n", "found"}, "found", "unexpected panic: x"},
		{[]string{"found\npanic: x\n"}, "found", ""},
		{[]string{"panic: boom\n"}, "panic: boom", ""},
	} {
		s, _ := session(t, tt.chunks...)
		_, err := s.Want(tt.want)
		if tt.err == "" {
			if err != nil {
				t.Errorf("%q: %v", tt.chunks, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || err.Error() != tt.err {
			t.Errorf("%q: %v, want %s", tt.chunks, err, tt.err)
		}
	}
}

func TestWantReportsFirstFailure(t *testing.T) {
	s, _ := session(t, "first\nsecond\nready")
	s.Fail = []*regexp.Regexp{regexp.MustCompile("second\n"), regexp.MustCompile("first\n")}
	_, err := s.Want("ready")
	if err == nil || err.Error() != "unexpected first" {
		t.Fatalf("got %v, want the first failure", err)
	}
}

func TestTimeout(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	s := New(r, io.Discard)
	defer s.Close()
	s.Timeout = 50 * time.Millisecond
	go w.Write([]byte("partial"))
	if _, err := s.Want("never"); err == nil || err.Error() != `timeout waiting for "never"` {
		t.Errorf("%v", err)
	}
	// What was printed is still there for the next Want.
	if before, err := s.Want("tial"); err != nil || before != "par" {
		t.Errorf("%q %v", before, err)
	}
}

func TestWantNot(t *testing.T) {
	s, _ := session(t, "soc: k1\r\nok\r\nsoc: virt\r\nend")
	if err := s.WantNot("soc: virt", "soc: k1"); err != nil {
		t.Error(err)
	}
	if err := s.WantNot("soc: virt", "end"); err == nil || !strings.Contains(err.Error(), `"soc: virt" before "end"`) {
		t.Errorf("%v", err)
	}
}

func TestSend(t *testing.T) {
	s, in := session(t)
	if err := s.Send("!rc\r"); err != nil || in.String() != "!rc\r" {
		t.Errorf("%q %v", in.String(), err)
	}
}
