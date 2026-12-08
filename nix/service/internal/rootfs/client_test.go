package rootfs

// A 9P2000 client for the tests, written from fcall(5) and stat(5)
// rather than from the server's encoders, so that both sides being
// wrong the same way does not go unnoticed.

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"bvflab/internal/ninep"
)

const (
	tversion = 100
	tauth    = 102
	tattach  = 104
	rerror   = 107
	twalk    = 110
	topen    = 112
	tcreate  = 114
	tread    = 116
	twrite   = 118
	tclunk   = 120
	tremove  = 122
	tstat    = 124
	twstat   = 126

	oread   = 0
	owrite  = 1
	ordwr   = 2
	otrunc  = 0x10
	orclose = 0x40
	dmdir   = 0x80000000

	nofid = ^uint32(0)
)

// enc builds a message body.
type enc []byte

func (e enc) u8(v uint8) enc   { return append(e, v) }
func (e enc) u16(v uint16) enc { return binary.LittleEndian.AppendUint16(e, v) }
func (e enc) u32(v uint32) enc { return binary.LittleEndian.AppendUint32(e, v) }
func (e enc) u64(v uint64) enc { return binary.LittleEndian.AppendUint64(e, v) }
func (e enc) s(v string) enc   { return append(e.u16(uint16(len(v))), v...) }

// dec reads a message body; a short body fails the test.
type dec struct {
	t *testing.T
	b []byte
}

func (d *dec) take(n int) []byte {
	d.t.Helper()
	if len(d.b) < n {
		d.t.Fatalf("short message: want %d more bytes, have %d", n, len(d.b))
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}
func (d *dec) u8() uint8   { return d.take(1)[0] }
func (d *dec) u16() uint16 { return binary.LittleEndian.Uint16(d.take(2)) }
func (d *dec) u32() uint32 { return binary.LittleEndian.Uint32(d.take(4)) }
func (d *dec) u64() uint64 { return binary.LittleEndian.Uint64(d.take(8)) }
func (d *dec) s() string   { return string(d.take(int(d.u16()))) }

type qid struct {
	typ  uint8
	vers uint32
	path uint64
}

func (d *dec) qid() qid { return qid{d.u8(), d.u32(), d.u64()} }

// dir is a stat record.
type dir struct {
	typ                uint16
	dev                uint32
	qid                qid
	mode, atime, mtime uint32
	length             uint64
	name, uid, gid     string
	muid               string
}

func (d *dec) dir() dir {
	d.t.Helper()
	n := int(d.u16())
	rest := len(d.b) - n
	r := dir{typ: d.u16(), dev: d.u32(), qid: d.qid(), mode: d.u32(), atime: d.u32(),
		mtime: d.u32(), length: d.u64(), name: d.s(), uid: d.s(), gid: d.s(), muid: d.s()}
	if len(d.b) != rest {
		d.t.Fatalf("stat record of %d bytes has %d", n, n+rest-len(d.b))
	}
	return r
}

// keep is a wstat record that changes nothing.
func keep() dir {
	return dir{typ: ^uint16(0), dev: ^uint32(0), qid: qid{0xff, ^uint32(0), ^uint64(0)},
		mode: ^uint32(0), atime: ^uint32(0), mtime: ^uint32(0), length: ^uint64(0)}
}

func (r dir) enc() enc {
	var e enc
	e = e.u16(r.typ).u32(r.dev).u8(r.qid.typ).u32(r.qid.vers).u64(r.qid.path).
		u32(r.mode).u32(r.atime).u32(r.mtime).u64(r.length).s(r.name).s(r.uid).s(r.gid).s(r.muid)
	return enc{}.u16(uint16(len(e))).append(e)
}

func (e enc) append(b []byte) enc { return append(e, b...) }

// wstatMsg is fid[4] nstat[2] stat[n]: the record has its own size too.
func wstatMsg(fid uint32, r dir) enc {
	st := r.enc()
	return enc{}.u32(fid).u16(uint16(len(st))).append(st)
}

// client is a connection to a server over a pipe.
type client struct {
	t     *testing.T
	c     net.Conn
	msize uint32
}

// dial serves fs on one end of a pipe and returns the other.
func dial(t *testing.T, fs ninep.Attacher) *client {
	t.Helper()
	a, b := net.Pipe()
	srv := ninep.NewServer(fs, ninep.WithUsers(func(ninep.UID, ninep.GID) (string, string) {
		return "bvflab", "bvflab"
	}))
	done := make(chan struct{})
	go func() { srv.Handle(a, a); close(done) }()
	t.Cleanup(func() {
		b.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return &client{t: t, c: b, msize: 8192}
}

// rpc sends a message with tag 1 and returns the reply's type and body.
func (c *client) rpc(typ uint8, body enc) (uint8, *dec) {
	c.t.Helper()
	c.c.SetDeadline(time.Now().Add(5 * time.Second))
	m := enc{}.u32(uint32(4 + 1 + 2 + len(body))).u8(typ).u16(1).append(body)
	if _, err := c.c.Write(m); err != nil {
		c.t.Fatalf("send: %v", err)
	}
	var hdr [7]byte
	if _, err := io.ReadFull(c.c, hdr[:]); err != nil {
		c.t.Fatalf("receive: %v", err)
	}
	size := binary.LittleEndian.Uint32(hdr[:])
	if size < 7 || size > c.msize {
		c.t.Fatalf("reply of %d bytes with msize %d", size, c.msize)
	}
	b := make([]byte, size-7)
	if _, err := io.ReadFull(c.c, b); err != nil {
		c.t.Fatalf("receive: %v", err)
	}
	if tag := binary.LittleEndian.Uint16(hdr[5:]); tag != 1 {
		c.t.Fatalf("reply tag %d", tag)
	}
	return hdr[4], &dec{t: c.t, b: b}
}

// call is rpc expecting success: the reply type is typ+1 and the body
// is consumed by the caller.
func (c *client) call(typ uint8, body enc) *dec {
	c.t.Helper()
	rt, d := c.rpc(typ, body)
	if rt == rerror {
		c.t.Fatalf("T%d: error %q", typ, d.s())
	}
	if rt != typ+1 {
		c.t.Fatalf("T%d: reply type %d", typ, rt)
	}
	return d
}

// fail is rpc expecting an error, which it returns.
func (c *client) fail(typ uint8, body enc) string {
	c.t.Helper()
	rt, d := c.rpc(typ, body)
	if rt != rerror {
		c.t.Fatalf("T%d: reply type %d, want Rerror", typ, rt)
	}
	return d.s()
}

func (c *client) version(msize uint32, v string) (uint32, string) {
	c.t.Helper()
	d := c.call(tversion, enc{}.u32(msize).s(v))
	m, s := d.u32(), d.s()
	if s != "unknown" && m < c.msize {
		c.msize = m
	}
	return m, s
}

// attach negotiates 9P2000 and attaches fid 0 to the root.
func (c *client) attach() {
	c.t.Helper()
	if _, v := c.version(8192, "9P2000"); v != "9P2000" {
		c.t.Fatalf("version %q", v)
	}
	c.call(tattach, enc{}.u32(0).u32(nofid).s("glenda").s("")).qid()
}

func walkMsg(fid, newfid uint32, names ...string) enc {
	e := enc{}.u32(fid).u32(newfid).u16(uint16(len(names)))
	for _, n := range names {
		e = e.s(n)
	}
	return e
}

// walk walks fid to newfid and returns the QIDs.
func (c *client) walk(fid, newfid uint32, names ...string) []qid {
	c.t.Helper()
	d := c.call(twalk, walkMsg(fid, newfid, names...))
	q := make([]qid, d.u16())
	for i := range q {
		q[i] = d.qid()
	}
	return q
}

func (c *client) open(fid uint32, mode uint8) (qid, uint32) {
	c.t.Helper()
	d := c.call(topen, enc{}.u32(fid).u8(mode))
	return d.qid(), d.u32()
}

func (c *client) create(fid uint32, name string, perm uint32, mode uint8) qid {
	c.t.Helper()
	d := c.call(tcreate, enc{}.u32(fid).s(name).u32(perm).u8(mode))
	q := d.qid()
	d.u32()
	return q
}

func (c *client) read(fid uint32, off uint64, n uint32) []byte {
	c.t.Helper()
	d := c.call(tread, enc{}.u32(fid).u64(off).u32(n))
	return d.take(int(d.u32()))
}

// readAll reads fid from 0 to the end.
func (c *client) readAll(fid uint32) []byte {
	c.t.Helper()
	var out []byte
	for {
		b := c.read(fid, uint64(len(out)), c.msize-24)
		if len(b) == 0 {
			return out
		}
		out = append(out, b...)
	}
}

func (c *client) write(fid uint32, off uint64, b string) {
	c.t.Helper()
	if n := c.call(twrite, enc{}.u32(fid).u64(off).u32(uint32(len(b))).append([]byte(b))).u32(); n != uint32(len(b)) {
		c.t.Fatalf("wrote %d of %d", n, len(b))
	}
}

func (c *client) clunk(fid uint32)  { c.t.Helper(); c.call(tclunk, enc{}.u32(fid)) }
func (c *client) remove(fid uint32) { c.t.Helper(); c.call(tremove, enc{}.u32(fid)) }

func (c *client) stat(fid uint32) dir {
	c.t.Helper()
	d := c.call(tstat, enc{}.u32(fid))
	d.u16()
	return d.dir()
}

func (c *client) wstat(fid uint32, r dir) {
	c.t.Helper()
	c.call(twstat, wstatMsg(fid, r))
}

// dirents reads an open directory's records, in reads of n bytes.
func (c *client) dirents(fid uint32, n uint32) map[string]dir {
	c.t.Helper()
	out := map[string]dir{}
	var off uint64
	for {
		b := c.read(fid, off, n)
		if len(b) == 0 {
			return out
		}
		off += uint64(len(b))
		d := &dec{t: c.t, b: b}
		for len(d.b) > 0 {
			r := d.dir()
			if _, ok := out[r.name]; ok {
				c.t.Fatalf("%s listed twice", r.name)
			}
			out[r.name] = r
		}
	}
}

func (q qid) String() string { return fmt.Sprintf("(%#x %d %d)", q.path, q.vers, q.typ) }
