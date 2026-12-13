// Package expect drives a console the way the CI's expect scripts do:
// wait for exact strings in what the machine prints, send it lines,
// and fail early on a panic.
package expect

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Session is a conversation with a console.  It is not safe for
// concurrent use.
type Session struct {
	w io.Writer
	// Timeout bounds each Want; 60 s if zero.
	Timeout time.Duration
	// Fail are patterns that end any Want that sees one before the
	// string it waits for, such as a panic message; they must match
	// a whole line.
	Fail []*regexp.Regexp
	// Log, if not nil, gets everything the console prints.
	Log io.Writer

	in   chan []byte // what the console prints, closed at EOF
	err  error       // why in was closed
	buf  []byte      // printed and not yet consumed
	eof  bool
	done chan struct{}
}

// Panic is the default failure pattern: a Plan 9 kernel panic.
var Panic = regexp.MustCompile(`panic: [^\r\n]*[\r\n]`)

// New starts reading r, the console's output; w is its input.
func New(r io.Reader, w io.Writer) *Session {
	s := &Session{w: w, Fail: []*regexp.Regexp{Panic}, in: make(chan []byte, 64), done: make(chan struct{})}
	go s.read(r)
	return s
}

func (s *Session) read(r io.Reader) {
	defer close(s.in)
	for {
		b := make([]byte, 4096)
		n, err := r.Read(b)
		if n > 0 {
			select {
			case s.in <- b[:n]:
			case <-s.done:
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				s.err = err
			}
			return
		}
	}
}

// Close stops reading.
func (s *Session) Close() {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
}

// Error is why a Want failed.
type Error struct {
	Want   string
	Reason string // "timeout", "eof" or "unexpected"
	Text   string // the failing line, or the last line before EOF
}

func (e *Error) Error() string {
	switch e.Reason {
	case "unexpected":
		return "unexpected " + e.Text
	case "eof":
		return fmt.Sprintf("eof waiting for %q: %s", e.Want, e.Text)
	}
	return fmt.Sprintf("timeout waiting for %q", e.Want)
}

// Want waits for str and returns what was printed before it.  What it
// returns and str itself are consumed.
func (s *Session) Want(str string) (string, error) {
	return s.wait(str, func(b []byte) (int, int) {
		i := bytes.Index(b, []byte(str))
		return i, i + len(str)
	})
}

// WantRe is Want for the first match of re.
func (s *Session) WantRe(re *regexp.Regexp) (string, error) {
	return s.wait(re.String(), func(b []byte) (int, int) {
		if m := re.FindIndex(b); m != nil {
			return m[0], m[1]
		}
		return -1, -1
	})
}

// wait is Want for what find finds in the console's output, as the
// bounds of the match or -1 if there is none yet.
func (s *Session) wait(what string, find func([]byte) (int, int)) (string, error) {
	d := s.Timeout
	if d == 0 {
		d = 60 * time.Second
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		// Which comes first decides, not which read brought it.
		i, j := find(s.buf)
		if m := s.failure(); m != nil && (i < 0 || m[0] < i) {
			return "", &Error{Want: what, Reason: "unexpected", Text: strings.TrimRight(string(s.buf[m[0]:m[1]]), "\r\n")}
		}
		if i >= 0 {
			before := string(s.buf[:i])
			s.buf = s.buf[j:]
			return before, nil
		}
		if s.eof {
			return "", &Error{Want: what, Reason: "eof", Text: lastLine(s.buf)}
		}
		select {
		case b, ok := <-s.in:
			if !ok {
				s.eof = true
				continue
			}
			if s.Log != nil {
				s.Log.Write(b)
			}
			s.buf = append(s.buf, b...)
		case <-timer.C:
			return "", &Error{Want: what, Reason: "timeout"}
		}
	}
}

// failure is where the first match of Fail is in what was printed, or
// nil.
func (s *Session) failure() []int {
	var first []int
	for _, re := range s.Fail {
		if m := re.FindIndex(s.buf); m != nil && (first == nil || m[0] < first[0]) {
			first = m
		}
	}
	return first
}

func lastLine(b []byte) string {
	l := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(l[len(l)-1])
}

// WantNot waits for str and fails if not appeared before it.
func (s *Session) WantNot(not, str string) error {
	before, err := s.Want(str)
	if err != nil {
		return err
	}
	if strings.Contains(before, not) {
		return fmt.Errorf("%q before %q", not, str)
	}
	return nil
}

// Send types str on the console.
func (s *Session) Send(str string) error {
	_, err := io.WriteString(s.w, str)
	return err
}
