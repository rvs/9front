package ninep

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nixy/internal/rootfs"
)

// serve serves dir on a port of the loopback, as nixy 9p does.
func serve(t *testing.T, dir string) URL {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	fs := rootfs.New(dir)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go fs.Serve(c)
		}
	}()
	return URL{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want URL
		err  string
	}{
		{s: "9p://fs/amd64/9pc64", want: URL{"fs", 564, "amd64/9pc64", ""}},
		{s: "9p://10.0.0.1:1564/riscv64/9rva23", want: URL{"10.0.0.1", 1564, "riscv64/9rva23", ""}},
		{s: "9p://[::1]/k", want: URL{"::1", 564, "k", ""}},
		{s: "9p://fs//a/../b/./k", want: URL{"fs", 564, "b/k", ""}},
		{s: "9p://fs/../../etc/k", want: URL{"fs", 564, "etc/k", ""}},
		{s: "9p://fs/k?aname=other", want: URL{"fs", 564, "k", "other"}},
		{s: "9p://fs/k?aname=a%2Fb", want: URL{"fs", 564, "k", "a/b"}},
		{s: "9p://fs/k?aname=", want: URL{"fs", 564, "k", ""}},
		{s: "9p://fs/k?aname=a+b", err: "an aname is"},
		{s: "9p://fs/k?aname=-r", err: "an aname is"},
		{s: "9p://fs/k?aname=a%22", err: "an aname is"},
		{s: "9p://fs/k?aname=a&aname=b", err: "once"},
		{s: "9p://fs/k?spec=a", err: "once"},
		{s: "9p://fs/", err: "names no file"},
		{s: "9p:///k", err: "not 9p://"},
		{s: "9p://u@fs/k", err: "not 9p://"},
		{s: "9p://fs:0/k", err: "bad port"},
		{s: "9p://fs:x/k", err: "9p:"},
		{s: "http://fs/k", err: "not 9p://"},
	} {
		u, err := Parse(tc.s)
		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.s, err, tc.err)
			}
		case err != nil:
			t.Errorf("%s: %v", tc.s, err)
		case u != tc.want:
			t.Errorf("%s: %+v, want %+v", tc.s, u, tc.want)
		}
	}
	if s := (URL{"fs", 564, "a/k", ""}).String(); s != "9p://fs/a/k" {
		t.Error(s)
	}
	if s := (URL{"::1", 1564, "k", ""}).String(); s != "9p://[::1]:1564/k" {
		t.Error(s)
	}
	if s := (URL{"fs", 564, "k", "a/b"}).String(); s != "9p://fs/k?aname=a%2Fb" {
		t.Error(s)
	}
}

func TestFetch(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("9front kernel "), 50000) // many reads
	for p, b := range map[string][]byte{"riscv64/9rva23": big, "empty": nil, "a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/deep": []byte("deep")} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, p), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u := serve(t, dir)
	for p, want := range map[string][]byte{"riscv64/9rva23": big, "empty": nil, "a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/deep": []byte("deep")} {
		u.Path = p
		got, err := Fetch(t.Context(), u)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, %v", p, len(got), err)
		}
	}
	for p, want := range map[string]string{"nonesuch": "not exist", "riscv64/nonesuch": "not exist", "riscv64": "is a directory",
		"a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/nonesuch": "not exist"} {
		u.Path = p
		if _, err := Fetch(t.Context(), u); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), u.String()) {
			t.Errorf("%s: err = %v, want %q", p, err, want)
		}
	}
}

func TestFetchGivesUp(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(5 * time.Second) // says nothing
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	u := URL{"127.0.0.1", l.Addr().(*net.TCPAddr).Port, "k", ""}
	t0 := time.Now()
	if _, err := Fetch(ctx, u); err == nil || time.Since(t0) > 2*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(t0))
	}
	// and a port with no server
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l2.Addr().(*net.TCPAddr).Port
	l2.Close()
	if _, err := Fetch(t.Context(), URL{"127.0.0.1", port, "k", ""}); err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Errorf("no server: %v", err)
	}
}

func TestFetchAttachesToTheAname(t *testing.T) {
	cl, sv := net.Pipe()
	defer cl.Close()
	go func() {
		defer sv.Close()
		read := func() []byte {
			var n [4]byte
			io.ReadFull(sv, n[:])
			m := make([]byte, binary.LittleEndian.Uint32(n[:])-4)
			io.ReadFull(sv, m)
			return m
		}
		reply := func(typ uint8, tag uint16, body []byte) {
			m := append(binary.LittleEndian.AppendUint16(append(make([]byte, 4), typ), tag), body...)
			binary.LittleEndian.PutUint32(m, uint32(len(m)))
			sv.Write(m)
		}
		read()
		reply(tversion+1, notag, append(p16(p32(nil, 8192), 6), "9P2000"...))
		// Tattach: tag, fid, afid, uname, aname; the error names the aname
		m := read()[1+2+4+4:]
		m = m[2+binary.LittleEndian.Uint16(m):]
		reply(rerror, 1, m)
	}()
	_, err := (&client{rw: cl}).fetch("other/tree", "k")
	if err == nil || !strings.Contains(err.Error(), "other/tree") {
		t.Errorf("attached to %v", err)
	}
}
