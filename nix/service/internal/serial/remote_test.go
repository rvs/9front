package serial

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSSH is an ssh that runs the remote command here.
func fakeSSH(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ssh")
	s := "#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift 2\nexec sh -c \"$1\"\n"
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSplitRemote(t *testing.T) {
	for _, c := range []struct {
		name, host, path string
		ok               bool
	}{
		{"/dev/ttyUSB3", "", "/dev/ttyUSB3", false},
		{"root@card:/dev/ttyUSB3", "root@card", "/dev/ttyUSB3", true},
		{"card:/dev/ttyUSB1", "card", "/dev/ttyUSB1", true},
		{"./a:b", "", "./a:b", false},
		{":/dev/x", "", "/dev/x", true},
	} {
		h, p, ok := SplitRemote(c.name)
		if h != c.host || p != c.path || ok != c.ok {
			t.Errorf("SplitRemote(%q) = %q %q %v", c.name, h, p, ok)
		}
	}
}

func readUntil(t *testing.T, l Line, want string) []byte {
	t.Helper()
	var got []byte
	buf := make([]byte, 256)
	deadline := time.Now().Add(5 * time.Second)
	for !bytes.Contains(got, []byte(want)) {
		if time.Now().After(deadline) {
			t.Fatalf("read %q, want %q", got, want)
		}
		n, _ := l.ReadTimeout(buf, 100*time.Millisecond)
		got = append(got, buf[:n]...)
	}
	return got
}

func TestRemoteConsole(t *testing.T) {
	m, slave := openPTY(t)
	m.Write([]byte("stale"))
	l, err := Dial("card:"+slave, 115200, true, fakeSSH(t))
	if err != nil {
		t.Fatal(err)
	}
	m.Write([]byte("OpenSBI\r\n\x00\xff"))
	if got := readUntil(t, l, "OpenSBI\r\n\x00\xff"); bytes.Contains(got, []byte("stale")) {
		t.Errorf("read %q, from before the port was opened", got)
	}
	if _, err := l.Write([]byte("cat /dev/cputype\n")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	buf := make([]byte, 64)
	for !bytes.Contains(got, []byte("cputype\n")) {
		m.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := m.Read(buf)
		if err != nil {
			t.Fatalf("typed %q: %v", got, err)
		}
		got = append(got, buf[:n]...)
	}
	l.Close()
}

func TestRemoteReadOnlyRefusesWrites(t *testing.T) {
	m, slave := openPTY(t)
	l, err := Dial("card:"+slave, 115200, false, fakeSSH(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	m.Write([]byte("sp says hi\r\n"))
	readUntil(t, l, "sp says hi")
	if _, err := l.Write([]byte("x")); err == nil {
		t.Error("wrote to a read-only port")
	}
}

func TestOnHost(t *testing.T) {
	if s := OnHost(":/dev/ttyUSB3", "root@card"); s != "root@card:/dev/ttyUSB3" {
		t.Error(s)
	}
	for _, n := range []string{"/dev/ttyUSB3", "other:/dev/ttyUSB3"} {
		if s := OnHost(n, "root@card"); s != n {
			t.Error(s)
		}
	}
	if _, err := Dial(":/dev/ttyUSB3", 115200, true, "false"); err == nil || !strings.Contains(err.Error(), "no host") {
		t.Errorf("Dial without a host: %v", err)
	}
}

func TestRemoteMissingPort(t *testing.T) {
	_, err := Dial("card:/dev/nonexistent-tty", 115200, true, fakeSSH(t))
	if err == nil || !strings.Contains(err.Error(), "card:/dev/nonexistent-tty") {
		t.Fatalf("err = %v", err)
	}
	t.Log(err)
}

func TestRemoteRefusesAFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "ttyUSB3")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "ttyUSB9")
	for _, name := range []string{f, missing} {
		if _, err := Dial("card:"+name, 115200, true, fakeSSH(t)); err == nil || !strings.Contains(err.Error(), "not a serial port") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := os.Stat(missing); err == nil {
		t.Errorf("%s was made", missing)
	}
}

func TestRemoteCloseEndsTheHostSide(t *testing.T) {
	_, slave := openPTY(t)
	ssh := fakeSSH(t)
	l, err := Dial("card:"+slave, 115200, true, ssh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Dial("card:"+slave, 115200, true, ssh); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("a second console: %v", err)
	}
	start := time.Now()
	l.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Close took %v", d)
	}
	/* the lock is free again */
	l, err = Dial("card:"+slave, 115200, true, ssh)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
