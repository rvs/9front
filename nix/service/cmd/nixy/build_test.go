package main

import (
	"io"
	"strings"
	"testing"
	"time"

	"nixy/internal/expect"
)

func TestWait(t *testing.T) {
	for _, c := range []struct {
		name, console string
		open          bool // the console stays open after it
		retry, ok     bool
		err           string
	}{
		{"pass", "boot\r\n# world amd64\r\nBATCH-PASS\r\n", false, false, true, ""},
		{"fail", "# world amd64\r\nbuildarch: world amd64 failed\r\nBATCH-FAIL\r\n", false, false, false, "the build failed"},
		{"idle", "# world amd64\r\nmk: partial", true, true, false, `printed nothing for 50ms after "# world amd64"`},
		{"stopped", "# world amd64\r\n", false, true, false, `stopped after "# world amd64"`},
		{"panic", "# world amd64\r\npanic: fault\r\n", true, true, false, `printed "panic: fault"`},
	} {
		r, w := io.Pipe()
		go func() {
			io.WriteString(w, c.console)
			if !c.open {
				w.Close()
			}
		}()
		s := expect.New(r, io.Discard)
		s.Timeout = 50 * time.Millisecond
		retry, err := wait(s)
		s.Close()
		w.Close()
		if retry != c.retry || (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: retry %v, error %v; want retry %v, error %q", c.name, retry, err, c.retry, c.err)
		}
	}
}
