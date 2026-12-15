package serial

import (
	"errors"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// openPTY returns the master side and the path of the slave side.
func openPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no ptys: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		t.Fatal(e)
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); e != 0 {
		t.Fatal(e)
	}
	return m, "/dev/pts/" + strconv.Itoa(int(n))
}

func TestReadsRawBytes(t *testing.T) {
	m, slave := openPTY(t)
	p, err := Open(slave, 115200)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Raw mode: CR is not translated and there is no line buffering.
	m.Write([]byte("U-Boot\r\npartial"))
	got := readFor(t, p, 15, time.Second)
	if got != "U-Boot\r\npartial" {
		t.Fatalf("got %q", got)
	}
}

func TestReadDeadline(t *testing.T) {
	_, slave := openPTY(t)
	p, err := Open(slave, 115200)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	start := time.Now()
	n, err := p.ReadTimeout(make([]byte, 10), 100*time.Millisecond)
	if n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if d := time.Since(start); d < 80*time.Millisecond || d > time.Second {
		t.Fatalf("waited %v", d)
	}
}

func TestDiscardDropsStaleInput(t *testing.T) {
	m, slave := openPTY(t)
	p, err := Open(slave, 115200)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	m.Write([]byte("stale"))
	time.Sleep(50 * time.Millisecond)
	if err := p.Discard(); err != nil {
		t.Fatal(err)
	}
	m.Write([]byte("fresh"))
	if got := readFor(t, p, 5, time.Second); got != "fresh" {
		t.Fatalf("got %q", got)
	}
}

func TestPortIsReadOnly(t *testing.T) {
	_, slave := openPTY(t)
	p, err := Open(slave, 115200)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.f.Write([]byte("x")); err == nil {
		t.Fatal("port accepted a write; it must be opened read-only")
	}
}

func TestRejectsUnknownBaud(t *testing.T) {
	_, slave := openPTY(t)
	if _, err := Open(slave, 12345); err == nil {
		t.Fatal("accepted 12345 baud")
	}
}

func TestRejectsNonTTY(t *testing.T) {
	if _, err := Open("/dev/null", 115200); err == nil {
		t.Fatal("accepted /dev/null")
	}
}

func readFor(t *testing.T, p *Port, want int, d time.Duration) string {
	t.Helper()
	var got []byte
	deadline := time.Now().Add(d)
	buf := make([]byte, 64)
	for len(got) < want && time.Now().Before(deadline) {
		n, err := p.ReadTimeout(buf, 50*time.Millisecond)
		got = append(got, buf[:n]...)
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
	}
	return string(got)
}

func TestConsoleTypesAndIsExclusive(t *testing.T) {
	m, slave := openPTY(t)
	p, err := OpenConsole(slave, 115200)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("!rc\r")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 10)
	m.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := m.Read(b); err != nil || string(b[:n]) != "!rc\r" {
		t.Fatalf("typed %q %v", b[:n], err)
	}
	if os.Geteuid() != 0 {
		// root may open an exclusive tty anyway
		if _, err := Open(slave, 115200); !errors.Is(err, syscall.EBUSY) {
			t.Errorf("second open: %v, want EBUSY", err)
		}
	}
	// Read waits without a deadline until there is input or the port
	// is closed.
	go func() {
		time.Sleep(50 * time.Millisecond)
		m.Write([]byte("% "))
	}()
	if n, err := p.Read(b); err != nil || string(b[:n]) != "% " {
		t.Fatalf("read %q %v", b[:n], err)
	}
	p.Close()
	q, err := Open(slave, 115200)
	if err != nil {
		t.Fatalf("after close: %v", err)
	}
	q.Close()
}

func TestRaw(t *testing.T) {
	_, slave := openPTY(t)
	f, err := os.OpenFile(slave, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	attrs := func() syscall.Termios {
		var a syscall.Termios
		if err := ioctl(int(f.Fd()), syscall.TCGETS, unsafe.Pointer(&a)); err != nil {
			t.Fatal(err)
		}
		return a
	}
	before := attrs()
	restore, err := Raw(f)
	if err != nil {
		t.Fatal(err)
	}
	raw := attrs()
	if raw.Lflag&(syscall.ICANON|syscall.ECHO|syscall.ISIG) != 0 || raw.Oflag&syscall.OPOST == 0 {
		t.Errorf("not raw: lflag %#x oflag %#x", raw.Lflag, raw.Oflag)
	}
	restore()
	if attrs() != before {
		t.Errorf("not restored")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := Raw(r); err == nil {
		t.Errorf("a pipe made raw")
	}
}
