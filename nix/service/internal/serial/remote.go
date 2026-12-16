package serial

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// A Line is a serial port, on this machine or on another one.
type Line interface {
	io.ReadWriteCloser
	ReadTimeout(b []byte, d time.Duration) (int, error)
	Discard() error
}

// Dial opens the port name: a path, opened as Open or, if console, as
// OpenConsole does, or HOST:PATH, the port PATH on HOST, an ssh
// destination, reached with the ssh program (ssh if empty).  As in
// scp, a name is HOST:PATH if it has a colon before any slash; a
// target fills in an empty HOST (OnHost).
func Dial(name string, baud int, console bool, ssh string) (Line, error) {
	host, path, ok := SplitRemote(name)
	if !ok {
		if console {
			return OpenConsole(name, baud)
		}
		return Open(name, baud)
	}
	return openRemote(host, path, baud, console, ssh)
}

// SplitRemote splits HOST:PATH; ok is false for a path here.
func SplitRemote(name string) (host, path string, ok bool) {
	i := strings.IndexByte(name, ':')
	if i < 0 || strings.Contains(name[:i], "/") {
		return "", name, false
	}
	return name[:i], name[i+1:], true
}

// OnHost makes :PATH the port PATH on host, and leaves other names be.
func OnHost(name, host string) string {
	if strings.HasPrefix(name, ":") {
		return host + name
	}
	return name
}

// ReadyTimeout bounds the wait for a remote port to open.
var ReadyTimeout = 30 * time.Second

const ready = "nixy-serial-ready\n"

// The remote end, for the host's sh: open the port, which must be a
// device, since <> would make a missing one a file, keep it to
// ourselves if flock(1) is there, set it raw at the rate, drop what
// it had buffered, say so and copy both ways until our ssh's
// standard input closes, which is how Close ends it.  A read-only
// port's input is thrown away.
const remoteScript = `d=%s
[ -c "$d" ] || { echo "$d: not a serial port" >&2; exit 1; }
exec 3%s"$d" || exit 1
if %s command -v flock >/dev/null; then flock -n 3 || { echo "$d: in use" >&2; exit 1; }; fi
stty %d raw -echo -echonl -iexten -crtscts clocal cs8 -cstopb -parenb <&3 || exit 1
timeout 0.2 cat <&3 >/dev/null 2>&1
printf 'nixy-serial-ready\n'
cat <&3 &
cat %s
kill $! 2>/dev/null
`

type remote struct {
	name    string
	cmd     *exec.Cmd
	r       *os.File       // ssh's standard output
	w       io.WriteCloser // ssh's standard input
	console bool
	pending []byte // read with the ready line
	stderr  bytes.Buffer
	done    chan struct{} // closed when ssh has exited
	once    sync.Once
}

func openRemote(host, path string, baud int, console bool, ssh string) (*remote, error) {
	if ssh == "" {
		ssh = "ssh"
	}
	if host == "" {
		return nil, fmt.Errorf("serial: %s: no host before the colon", host+":"+path)
	}
	if path == "" {
		return nil, fmt.Errorf("serial: %s:: no path", host)
	}
	mode, lock, in := "<", "false &&", ">/dev/null"
	if console {
		mode, lock, in = "<>", "", ">&3"
	}
	script := fmt.Sprintf(remoteScript, quote(path), mode, lock, baud, in)
	/* not -tt: a pty on the host would not pass every byte */
	cmd := exec.Command(ssh, "-T", "-o", "BatchMode=yes", "-o", "ServerAliveInterval=15",
		"--", host, "exec sh -c "+quote(script))
	c := &remote{name: host + ":" + path, cmd: cmd, console: console, done: make(chan struct{})}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = w
	cmd.Stderr = &c.stderr
	if c.w, err = cmd.StdinPipe(); err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return nil, fmt.Errorf("serial: %s: %w", c.name, err)
	}
	w.Close()
	c.r = r
	go func() {
		cmd.Wait()
		close(c.done)
	}()
	if err := c.awaitReady(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// awaitReady reads up to the ready line, which the host prints once
// the port is open and idle.
func (c *remote) awaitReady() error {
	var got []byte
	deadline := time.Now().Add(ReadyTimeout)
	buf := make([]byte, 256)
	for {
		if i := bytes.Index(got, []byte(ready)); i >= 0 {
			c.pending = got[i+len(ready):]
			return nil
		}
		c.r.SetReadDeadline(deadline)
		n, err := c.r.Read(buf)
		got = append(got, buf[:n]...)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("serial: %s: not open after %v", c.name, ReadyTimeout)
		}
		if err != nil {
			<-c.done
			msg := strings.TrimSpace(c.stderr.String())
			if msg == "" {
				msg = c.cmd.ProcessState.String()
			}
			return fmt.Errorf("serial: %s: %s", c.name, msg)
		}
	}
}

func (c *remote) ReadTimeout(b []byte, d time.Duration) (int, error) {
	if len(c.pending) > 0 {
		return c.take(b), nil
	}
	if err := c.r.SetReadDeadline(time.Now().Add(d)); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (c *remote) Read(b []byte) (int, error) {
	if len(c.pending) > 0 {
		return c.take(b), nil
	}
	if err := c.r.SetReadDeadline(time.Time{}); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (c *remote) take(b []byte) int {
	n := copy(b, c.pending)
	c.pending = c.pending[n:]
	return n
}

func (c *remote) Write(b []byte) (int, error) {
	if !c.console {
		return 0, fmt.Errorf("serial: %s is read-only", c.name)
	}
	return c.w.Write(b)
}

// Discard drops what has come and what comes in the next 50 ms: the
// host's buffer cannot be flushed from here.
func (c *remote) Discard() error {
	c.pending = nil
	buf := make([]byte, 4096)
	for {
		if _, err := c.ReadTimeout(buf, 50*time.Millisecond); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return nil
			}
			return err
		}
	}
}

// Close ends the remote end by closing its input, and ssh if it does
// not exit soon.
func (c *remote) Close() error {
	c.once.Do(func() {
		c.w.Close()
		select {
		case <-c.done:
		case <-time.After(3 * time.Second):
			c.cmd.Process.Kill()
			<-c.done
		}
		c.r.Close()
	})
	return nil
}

// quote quotes s for sh.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
