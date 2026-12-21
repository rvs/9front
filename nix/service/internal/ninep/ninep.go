// Package ninep reads a file from a 9P2000 server (intro(5)), such as
// the root that nixy 9p serves, so that a kernel can be booted from
// the tree it mounts.  It attaches with no authentication.
package ninep

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// Port is 9P's port, 9fs, the one that a kernel's tcp boot dials.
const Port = 564

// MaxFile is the size of the largest file that Fetch reads.
const MaxFile = 1 << 30

// A URL is 9p://HOST[:PORT]/PATH[?aname=ANAME]: the file PATH of the
// tree that the server on HOST serves at PORT, 564 if not given, to an
// attach with ANAME, its main tree if not given.
type URL struct {
	Host  string
	Port  int
	Path  string // without the leading slash
	Aname string
}

// IsURL says whether s is meant as a 9p:// URL.
func IsURL(s string) bool { return strings.HasPrefix(s, "9p://") }

// Parse parses a 9p:// URL.
func Parse(s string) (URL, error) {
	rest, ok := strings.CutPrefix(s, "9p://")
	if !ok {
		return URL{}, fmt.Errorf("9p: %q is not 9p://host[:port]/path", s)
	}
	// a scheme cannot begin with a digit, so url.Parse gets another
	u, err := url.Parse("ninep://" + rest)
	if err != nil {
		return URL{}, fmt.Errorf("9p: %q: %v", s, errors.Unwrap(err))
	}
	if u.Host == "" || u.User != nil || u.Fragment != "" {
		return URL{}, fmt.Errorf("9p: %q is not 9p://host[:port]/path[?aname=name]", s)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return URL{}, fmt.Errorf("9p: %q: %v", s, err)
	}
	r := URL{Host: u.Hostname(), Port: Port, Path: strings.TrimPrefix(path.Clean("/"+u.Path), "/")}
	for k, v := range q {
		if k != "aname" || len(v) != 1 {
			return URL{}, fmt.Errorf("9p: %q: the query is aname=name, once", s)
		}
		r.Aname = v[0]
	}
	if !GoodAname(r.Aname) {
		return URL{}, fmt.Errorf("9p: %q: an aname is letters, digits and ._+/:@,=- not first", s)
	}
	if p := u.Port(); p != "" {
		if r.Port, err = strconv.Atoi(p); err != nil || r.Port < 1 || r.Port > 65535 {
			return URL{}, fmt.Errorf("9p: %q: bad port", s)
		}
	}
	if r.Path == "" {
		return URL{}, fmt.Errorf("9p: %q names no file", s)
	}
	return r, nil
}

// GoodAname says whether a is an aname that can go on a kernel's
// command line, and in bootrc's mount, as it is: empty, or of letters,
// digits and ._+/:@,=-, not beginning with -.
func GoodAname(a string) bool {
	if strings.HasPrefix(a, "-") {
		return false
	}
	for _, c := range a {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("._+/:@,=-", c)) {
			return false
		}
	}
	return true
}

// Addr is the server's address, for net.Dial.
func (u URL) Addr() string { return net.JoinHostPort(u.Host, strconv.Itoa(u.Port)) }

func (u URL) String() string {
	h := u.Host
	if u.Port != Port {
		h = u.Addr()
	} else if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	s := "9p://" + h + "/" + u.Path
	if u.Aname != "" {
		s += "?aname=" + url.QueryEscape(u.Aname)
	}
	return s
}

const (
	tversion = 100
	tattach  = 104
	rerror   = 107
	twalk    = 110
	topen    = 112
	tread    = 116
	tclunk   = 120

	notag    = 0xffff
	nofid    = ^uint32(0)
	msize    = 64<<10 + ioHdr
	ioHdr    = 24
	maxWelem = 16
	qtdir    = 0x80
)

// Fetch reads the file that u names.  ctx bounds the whole of it.
func Fetch(ctx context.Context, u URL) ([]byte, error) {
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", u.Addr())
	if err != nil {
		return nil, fmt.Errorf("9p: %w", err)
	}
	defer nc.Close()
	if dl, ok := ctx.Deadline(); ok {
		nc.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { nc.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	b, err := (&client{rw: nc}).fetch(u.Aname, u.Path)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("9p: %s: %w", u, err)
	}
	return b, nil
}

type client struct {
	rw    io.ReadWriter
	msize uint32
}

// fetch attaches to aname as the user, walks to name and reads it all.
func (c *client) fetch(aname, name string) ([]byte, error) {
	r, err := c.rpc(tversion, notag, p32(nil, msize), "9P2000")
	if err != nil {
		return nil, err
	}
	if len(r) < 6 {
		return nil, errors.New("short Rversion")
	}
	c.msize = min(binary.LittleEndian.Uint32(r), msize)
	if v := string(r[6:]); !strings.HasPrefix(v, "9P2000") || c.msize <= ioHdr {
		return nil, fmt.Errorf("the server speaks %q with msize %d", v, c.msize)
	}
	if _, err := c.rpc(tattach, 1, p32(p32(nil, 0), nofid), user(), aname); err != nil {
		return nil, err
	}
	elems := strings.Split(name, "/")
	from := uint32(0)
	for len(elems) > 0 {
		n := min(len(elems), maxWelem)
		r, err := c.rpc(twalk, 1, p16(p32(p32(nil, from), 1), uint16(n)), elems[:n]...)
		if err != nil {
			return nil, err
		}
		if len(r) < 2 || int(binary.LittleEndian.Uint16(r)) != n {
			return nil, os.ErrNotExist
		}
		elems, from = elems[n:], 1
	}
	if from == 0 {
		return nil, errors.New("no file")
	}
	r, err = c.rpc(topen, 1, append(p32(nil, 1), 0))
	if err != nil {
		return nil, err
	}
	if len(r) < 17 {
		return nil, errors.New("short Ropen")
	}
	if r[0]&qtdir != 0 {
		return nil, errors.New("is a directory")
	}
	count := c.msize - ioHdr
	if iounit := binary.LittleEndian.Uint32(r[13:]); iounit != 0 && iounit < count {
		count = iounit
	}
	var b []byte
	for {
		r, err := c.rpc(tread, 1, p32(p64(p32(nil, 1), uint64(len(b))), count))
		if err != nil {
			return nil, err
		}
		if len(r) < 4 || int(binary.LittleEndian.Uint32(r)) != len(r)-4 {
			return nil, errors.New("bad Rread")
		}
		if len(r) == 4 {
			break
		}
		if b = append(b, r[4:]...); len(b) > MaxFile {
			return nil, fmt.Errorf("more than %d bytes", MaxFile)
		}
	}
	c.rpc(tclunk, 1, p32(nil, 1))
	return b, nil
}

// rpc sends a T-message of fixed fields and strings, and returns the
// body of its answer, or the server's error.  Requests are one at a
// time, so the tag only has to be NOTAG for Tversion.
func (c *client) rpc(typ uint8, tag uint16, fixed []byte, strs ...string) ([]byte, error) {
	m := append(binary.LittleEndian.AppendUint16(append(make([]byte, 4), typ), tag), fixed...)
	for _, s := range strs {
		m = append(p16(m, uint16(len(s))), s...)
	}
	binary.LittleEndian.PutUint32(m, uint32(len(m)))
	if _, err := c.rw.Write(m); err != nil {
		return nil, err
	}
	var hdr [7]byte
	if _, err := io.ReadFull(c.rw, hdr[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(hdr[:])
	if size < 7 || (c.msize != 0 && size > c.msize) || size > msize {
		return nil, fmt.Errorf("bad message size %d", size)
	}
	body := make([]byte, size-7)
	if _, err := io.ReadFull(c.rw, body); err != nil {
		return nil, err
	}
	switch rt := hdr[4]; {
	case rt == rerror:
		if len(body) < 2 {
			return nil, errors.New("short Rerror")
		}
		return nil, errors.New(string(body[2:]))
	case rt != typ+1 || binary.LittleEndian.Uint16(hdr[5:]) != tag:
		return nil, fmt.Errorf("answer %d to message %d", rt, typ)
	}
	return body, nil
}

// user is who attaches: the user here, or none.
func user() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "none"
}

func p16(b []byte, v uint16) []byte { return binary.LittleEndian.AppendUint16(b, v) }
func p32(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
func p64(b []byte, v uint64) []byte { return binary.LittleEndian.AppendUint64(b, v) }
