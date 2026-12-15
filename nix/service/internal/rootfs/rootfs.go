// Package rootfs serves a directory to a 9front kernel as its root, over
// plain 9P2000 (intro(5)), through an os.Root: nothing outside the
// directory is reachable, whatever symlinks the tree holds, since the
// tree is a pull request's.  Symlinks inside are followed, so that a
// client without symlinks sees what they point to.  Owners cannot
// change; there is no authentication.
package rootfs

import (
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	tversion = 100 + 2*iota
	tauth
	tattach
	terror // illegal
	tflush
	twalk
	topen
	tcreate
	tread
	twrite
	tclunk
	tremove
	tstat
	twstat
)

var tnames = [...]string{"version", "auth", "attach", "", "flush", "walk", "open",
	"create", "read", "write", "clunk", "remove", "stat", "wstat"}

// tname is the name of T-message type typ.
func tname(typ uint8) string {
	if i := int(typ) - tversion; i >= 0 && i%2 == 0 && i/2 < len(tnames) && tnames[i/2] != "" {
		return "T" + tnames[i/2]
	}
	return "T" + strconv.Itoa(int(typ))
}

const (
	rerror   = 107
	nofid    = ^uint32(0)
	maxMsize = 1 << 20
	ioHdr    = 24 // IOHDRSZ
	maxWelem = 16

	oread, owrite, ordwr, oexec = 0, 1, 2, 3
	otrunc, orclose             = 0x10, 0x40

	dmdir, dmtmp = 0x80000000, 0x04000000
)

// FS serves dir.  When dir is a symlink, each attach serves its target
// at the time: the agent swaps the link to the next job's tree.
type FS struct {
	dir string
	// Users names owners; by default from the user database.
	Users func(uid, gid uint32) (string, string)
	// Logf, if not nil, is told of each request and how it was answered.
	Logf func(format string, args ...any)
}

// New serves dir, which need not exist until the first attach.
func New(dir string) *FS { return &FS{dir: dir} }

// Close is a no-op: each connection owns the roots it attached.
func (*FS) Close() error { return nil }

type fid struct {
	root   *os.Root
	path   string // slash-separated below root; "." is the root
	f      *os.File
	mode   uint8 // open mode
	rclose bool
	isdir  bool
	// directory reads: the next offset, names not yet stat'ed and
	// records not yet returned
	doff    uint64
	ents    []string
	pending [][]byte
}

type conn struct {
	fs    *FS
	msize uint32
	fids  map[uint32]*fid
	roots []*os.Root
}

// Serve answers 9P2000 requests on rw, one at a time, until it fails or
// closes: the kernel needs no concurrency from a disk-backed server, and
// a flush then always finds its request answered.
func (fs *FS) Serve(rw io.ReadWriteCloser) error {
	c := &conn{fs: fs, msize: 8192 + ioHdr, fids: map[uint32]*fid{}}
	defer func() {
		for _, f := range c.fids {
			c.clunk(f)
		}
		for _, r := range c.roots {
			r.Close()
		}
		rw.Close()
	}()
	var hdr [7]byte
	for {
		if _, err := io.ReadFull(rw, hdr[:]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint32(hdr[:])
		if size < 7 || size > c.msize {
			return errors.New("9p: bad message size")
		}
		body := make([]byte, size-7)
		if _, err := io.ReadFull(rw, body); err != nil {
			return err
		}
		typ, tag := hdr[4], binary.LittleEndian.Uint16(hdr[5:])
		m := &msg{b: body, trace: fs.Logf != nil}
		r, err := c.handle(typ, m)
		if err == nil && m.short {
			err = errors.New("bad message")
		}
		rt, status := typ+1, "ok"
		if err != nil {
			status = errstr(err)
			rt, r = rerror, put(nil, status)
		}
		if fs.Logf != nil {
			fs.Logf("%s tag %d %q: %s", tname(typ), tag, m.strs, status)
		}
		out := binary.LittleEndian.AppendUint32(nil, uint32(7+len(r)))
		out = binary.LittleEndian.AppendUint16(append(out, rt), tag)
		if _, err := rw.Write(append(out, r...)); err != nil {
			return err
		}
	}
}

// msg decodes a request body; reading past its end sets short.  With
// trace, the strings decoded are kept for the log.
type msg struct {
	b     []byte
	short bool
	trace bool
	strs  []string
}

func (m *msg) take(n int) []byte {
	if len(m.b) < n {
		m.short, m.b = true, nil
		return make([]byte, n)
	}
	p := m.b[:n]
	m.b = m.b[n:]
	return p
}
func (m *msg) u8() uint8   { return m.take(1)[0] }
func (m *msg) u16() uint16 { return binary.LittleEndian.Uint16(m.take(2)) }
func (m *msg) u32() uint32 { return binary.LittleEndian.Uint32(m.take(4)) }
func (m *msg) u64() uint64 { return binary.LittleEndian.Uint64(m.take(8)) }
func (m *msg) s() string {
	s := string(m.take(int(m.u16())))
	if m.trace {
		m.strs = append(m.strs, s)
	}
	return s
}

func p16(b []byte, v uint16) []byte { return binary.LittleEndian.AppendUint16(b, v) }
func p32(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
func p64(b []byte, v uint64) []byte { return binary.LittleEndian.AppendUint64(b, v) }
func put(b []byte, s string) []byte { return append(p16(b, uint16(len(s))), s...) }

type wqid struct {
	typ  uint8
	vers uint32
	path uint64
}

func (q wqid) put(b []byte) []byte { return p64(p32(append(b, q.typ), q.vers), q.path) }

func qidOf(fi fs.FileInfo) wqid {
	st := fi.Sys().(*syscall.Stat_t)
	q := wqid{vers: uint32(mtim(st).Sec) ^ uint32(mtim(st).Nsec) ^ uint32(st.Size), path: st.Ino}
	if fi.IsDir() {
		q.typ = 0x80
	}
	return q
}

var (
	errNoFid   = errors.New("unknown fid")
	errInUse   = errors.New("fid in use")
	errOpen    = errors.New("fid already open")
	errNotOpen = errors.New("fid not open for that")
	errPerm    = errors.New("permission denied")
	errIsDir   = errors.New("is a directory")
	errBadName = errors.New("bad file name")
	errBadArg  = errors.New("bad use of fid")
)

// errstr is the Plan 9 wording of err; some programs match it.
func errstr(err error) string {
	var e syscall.Errno
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "file does not exist"
	case errors.Is(err, fs.ErrExist):
		return "file already exists"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.As(err, &e):
		switch e {
		case syscall.ENOTEMPTY:
			return "directory not empty"
		case syscall.ENOTDIR:
			return "not a directory"
		case syscall.EISDIR:
			return "is a directory"
		case syscall.ENOSPC:
			return "file system full"
		}
		return e.Error()
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

func (c *conn) get(n uint32) (*fid, error) {
	f, ok := c.fids[n]
	if !ok {
		return nil, errNoFid
	}
	return f, nil
}

func (c *conn) handle(typ uint8, m *msg) ([]byte, error) {
	if typ == tversion {
		msize, v := m.u32(), m.s()
		for _, f := range c.fids {
			c.clunk(f)
		}
		clear(c.fids)
		if v != "9P2000" && !strings.HasPrefix(v, "9P2000.") || strings.HasPrefix(v, "9P2000.L") || msize < 256 {
			return put(p32(nil, c.msize), "unknown"), nil
		}
		c.msize = min(msize, maxMsize)
		return put(p32(nil, c.msize), "9P2000"), nil
	}
	switch typ {
	case tauth:
		return nil, errors.New("authentication not required")
	case tattach:
		return c.attach(m.u32(), m.u32())
	case tflush:
		return nil, nil // requests are answered in order
	}
	n := m.u32()
	f, err := c.get(n)
	if err != nil {
		return nil, err
	}
	switch typ {
	case twalk:
		return c.walk(n, f, m)
	case topen:
		return c.open(f, m.u8())
	case tcreate:
		return c.create(f, m.s(), m.u32(), m.u8())
	case tread:
		return c.read(f, m.u64(), m.u32())
	case twrite:
		off, k := m.u64(), m.u32()
		data := m.take(int(k))
		if f.f == nil || f.mode&3 == oread || f.mode&3 == oexec {
			return nil, errNotOpen
		}
		k1, err := f.f.WriteAt(data, int64(off))
		if err != nil {
			return nil, err
		}
		return p32(nil, uint32(k1)), nil
	case tclunk, tremove:
		delete(c.fids, n)
		if typ == tremove {
			f.rclose = true
		}
		return nil, c.clunk(f)
	case tstat:
		d, err := c.stat(f.root, f.path)
		if err != nil {
			return nil, err
		}
		return append(p16(nil, uint16(len(d))), d...), nil
	case twstat:
		m.u16()
		return nil, c.wstat(f, m)
	}
	return nil, errors.New("bad message type")
}

func (c *conn) attach(n, afid uint32) ([]byte, error) {
	if afid != nofid {
		return nil, errors.New("authentication not required")
	}
	if _, ok := c.fids[n]; ok {
		return nil, errInUse
	}
	target, err := filepath.EvalSymlinks(c.fs.dir)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(target)
	if err != nil {
		return nil, err
	}
	fi, err := r.Stat(".")
	if err != nil {
		r.Close()
		return nil, err
	}
	c.roots = append(c.roots, r)
	c.fids[n] = &fid{root: r, path: ".", isdir: true}
	return qidOf(fi).put(nil), nil
}

// clunk closes f and, if it is to be removed, removes it.
func (c *conn) clunk(f *fid) error {
	if f.f != nil {
		f.f.Close()
	}
	if f.rclose {
		if f.path == "." {
			return errPerm
		}
		return f.root.Remove(f.path)
	}
	return nil
}

func badName(name string) bool {
	return name == "" || name == "." || name == ".." || strings.Contains(name, "/")
}

// walk: ".." climbs, stopping at the root, and a walk that fails after
// the first name returns the QIDs so far without making newfid.
func (c *conn) walk(n uint32, f *fid, m *msg) ([]byte, error) {
	nf, nw := m.u32(), int(m.u16())
	if nw > maxWelem {
		return nil, errors.New("too many names in walk")
	}
	if f.f != nil {
		return nil, errOpen
	}
	if _, ok := c.fids[nf]; ok && nf != n {
		return nil, errInUse
	}
	p, isdir := f.path, f.isdir
	out := p16(nil, 0)
	for i := 0; i < nw; i++ {
		name := m.s()
		var err error
		switch {
		case !isdir:
			err = errors.New("walk in non-directory")
		case name == "..":
			p = path.Dir(p)
		case badName(name):
			err = errBadName
		default:
			p = path.Join(p, name)
		}
		var fi fs.FileInfo
		if err == nil {
			fi, err = f.root.Stat(p)
		}
		if err != nil {
			if i == 0 {
				return nil, err
			}
			binary.LittleEndian.PutUint16(out, uint16(i))
			return out, nil
		}
		isdir = fi.IsDir()
		out = qidOf(fi).put(out)
	}
	binary.LittleEndian.PutUint16(out, uint16(nw))
	c.fids[nf] = &fid{root: f.root, path: p, isdir: isdir}
	return out, nil
}

func osflags(mode uint8) int {
	fl := os.O_RDONLY
	switch mode & 3 {
	case owrite:
		fl = os.O_WRONLY
	case ordwr:
		fl = os.O_RDWR
	}
	if mode&otrunc != 0 {
		fl |= os.O_TRUNC
	}
	return fl
}

func (c *conn) opened(f *fid, of *os.File, p string, mode uint8) ([]byte, error) {
	fi, err := of.Stat()
	if err != nil {
		of.Close()
		return nil, err
	}
	f.f, f.path, f.isdir, f.mode, f.rclose = of, p, fi.IsDir(), mode, mode&orclose != 0
	return p32(qidOf(fi).put(nil), c.msize-ioHdr), nil
}

func (c *conn) open(f *fid, mode uint8) ([]byte, error) {
	if f.f != nil {
		return nil, errOpen
	}
	if f.isdir && (mode&3 == owrite || mode&3 == ordwr || mode&(otrunc|orclose) != 0) {
		return nil, errIsDir
	}
	of, err := f.root.OpenFile(f.path, osflags(mode), 0)
	if err != nil {
		return nil, err
	}
	return c.opened(f, of, f.path, mode)
}

// create: the directory's permissions bound the new file's, and the
// fid becomes the new file, open; see open(5).  DMTMP only tells
// backups to skip the file; 9front's compilers set it.
func (c *conn) create(f *fid, name string, perm uint32, mode uint8) ([]byte, error) {
	perm &^= dmtmp
	switch {
	case f.f != nil:
		return nil, errOpen
	case !f.isdir:
		return nil, errors.New("create in non-directory")
	case badName(name):
		return nil, errBadName
	case perm&^(dmdir|0777) != 0:
		return nil, errors.New("append-only and exclusive files are not supported")
	}
	dfi, err := f.root.Stat(f.path)
	if err != nil {
		return nil, err
	}
	dp := uint32(dfi.Mode().Perm())
	p := path.Join(f.path, name)
	if perm&dmdir != 0 {
		if mode&3 == owrite || mode&3 == ordwr || mode&otrunc != 0 {
			return nil, errIsDir
		}
		perm = perm & (^uint32(0777) | dp) & 0777
		if err := f.root.Mkdir(p, fs.FileMode(perm)); err != nil {
			return nil, err
		}
		// The mode is the client's, not narrowed by our umask.
		if err := f.root.Chmod(p, fs.FileMode(perm)); err != nil {
			return nil, err
		}
		of, err := f.root.Open(p)
		if err != nil {
			return nil, err
		}
		return c.opened(f, of, p, oread)
	}
	perm = perm & (^uint32(0666) | dp) & 0777
	of, err := f.root.OpenFile(p, osflags(mode)|os.O_CREATE|os.O_EXCL, fs.FileMode(perm))
	if err != nil {
		return nil, err
	}
	if err := of.Chmod(fs.FileMode(perm)); err != nil {
		of.Close()
		return nil, err
	}
	return c.opened(f, of, p, mode)
}

func (c *conn) read(f *fid, off uint64, n uint32) ([]byte, error) {
	n = min(n, c.msize-ioHdr)
	if f.f == nil || f.mode&3 == owrite {
		return nil, errNotOpen
	}
	if f.isdir {
		return c.readdir(f, off, n)
	}
	b := make([]byte, 4+n)
	k, err := f.f.ReadAt(b[4:], int64(off))
	if err != nil && err != io.EOF {
		return nil, err
	}
	binary.LittleEndian.PutUint32(b, uint32(k))
	return b[:4+k], nil
}

type stat9 struct {
	wqid                 wqid
	mode, atime, mtime   uint32
	length               uint64
	name, uid, gid, muid string
}

func (c *conn) dirOf(fi fs.FileInfo, name string) stat9 {
	st := fi.Sys().(*syscall.Stat_t)
	d := stat9{wqid: qidOf(fi), mode: uint32(fi.Mode().Perm()), atime: uint32(atim(st).Sec),
		mtime: uint32(mtim(st).Sec), length: uint64(fi.Size()), name: name}
	if fi.IsDir() {
		d.mode |= dmdir
		d.length = 0
	}
	d.uid, d.gid = c.users(st.Uid, st.Gid)
	d.muid = d.uid
	return d
}

func (d stat9) put(b []byte) []byte {
	n := 2 + 4 + 13 + 4*3 + 8 + 2*4 + len(d.name) + len(d.uid) + len(d.gid) + len(d.muid)
	b = p32(p16(p16(b, uint16(n)), 0), 0)
	b = p64(p32(p32(p32(d.wqid.put(b), d.mode), d.atime), d.mtime), d.length)
	return put(put(put(put(b, d.name), d.uid), d.gid), d.muid)
}

func (c *conn) stat(r *os.Root, p string) ([]byte, error) {
	fi, err := r.Stat(p)
	if err != nil {
		return nil, err
	}
	name := path.Base(p)
	if p == "." {
		name = "/"
	}
	return c.dirOf(fi, name).put(nil), nil
}

var names sync.Map // "u123" or "g123" -> name

func (c *conn) users(uid, gid uint32) (string, string) {
	if c.fs.Users != nil {
		return c.fs.Users(uid, gid)
	}
	look := func(k string, id uint32) string {
		if v, ok := names.Load(k); ok {
			return v.(string)
		}
		s := strconv.FormatUint(uint64(id), 10)
		if k[0] == 'u' {
			if x, err := user.LookupId(s); err == nil {
				s = x.Username
			}
		} else if x, err := user.LookupGroupId(s); err == nil {
			s = x.Name
		}
		names.Store(k, s)
		return s
	}
	return look("u"+strconv.Itoa(int(uid)), uid), look("g"+strconv.Itoa(int(gid)), gid)
}

// readdir returns whole stat records from off, which must be 0 or where
// the last read ended.  Entries that cannot be stat'ed within the root,
// such as links pointing out, are left out.
func (c *conn) readdir(f *fid, off uint64, n uint32) ([]byte, error) {
	if off == 0 {
		if _, err := f.f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		names, err := f.f.Readdirnames(-1)
		if err != nil {
			return nil, err
		}
		f.doff, f.ents, f.pending = 0, names, nil
	} else if off != f.doff {
		return nil, errors.New("bad offset in directory read")
	}
	out := p32(nil, 0)
	for {
		for len(f.pending) == 0 && len(f.ents) > 0 {
			name := f.ents[0]
			f.ents = f.ents[1:]
			if fi, err := f.root.Stat(path.Join(f.path, name)); err == nil {
				f.pending = append(f.pending, c.dirOf(fi, name).put(nil))
			}
		}
		if len(f.pending) == 0 || len(out)-4+len(f.pending[0]) > int(n) {
			break
		}
		out = append(out, f.pending[0]...)
		f.pending = f.pending[1:]
	}
	if len(out) == 4 && len(f.pending) > 0 {
		return nil, errors.New("read too small for a directory entry")
	}
	binary.LittleEndian.PutUint32(out, uint32(len(out)-4))
	f.doff += uint64(len(out) - 4)
	return out, nil
}

// wstat changes what it can: the name within the directory, length,
// permissions and times; all "don't touch" is a sync.  Owners cannot
// change; muid is ignored, as Linux sets it when renaming.
func (c *conn) wstat(f *fid, m *msg) error {
	m.u16()
	typ, dev := m.u16(), m.u32()
	qt, _, _ := m.u8(), m.u32(), m.u64()
	mode, atime, mtime, length := m.u32(), m.u32(), m.u32(), m.u64()
	name, uid, gid, _ := m.s(), m.s(), m.s(), m.s()
	if m.short {
		return errors.New("bad stat record")
	}
	fi, err := f.root.Stat(f.path)
	if err != nil {
		return err
	}
	cur := c.dirOf(fi, path.Base(f.path))
	const k16, k32, k64 = ^uint16(0), ^uint32(0), ^uint64(0)
	if typ != k16 && typ != 0 || dev != k32 && dev != 0 || qt != 0xff && qt != cur.wqid.typ ||
		uid != "" && uid != cur.uid || gid != "" && gid != cur.gid {
		return errPerm
	}
	if mode != k32 && (mode&dmdir != cur.mode&dmdir || mode&^(dmdir|0777) != 0) {
		return errBadArg
	}
	if length != k64 && fi.IsDir() && length != 0 {
		return errIsDir
	}
	rename := name != "" && name != cur.name
	if rename && (f.path == "." || badName(name)) {
		return errBadName
	}
	if mode != k32 {
		if err := f.root.Chmod(f.path, fs.FileMode(mode&0777)); err != nil {
			return err
		}
	}
	if length != k64 && !fi.IsDir() {
		w, err := f.root.OpenFile(f.path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		err = w.Truncate(int64(length))
		w.Close()
		if err != nil {
			return err
		}
	}
	if atime != k32 || mtime != k32 {
		st := fi.Sys().(*syscall.Stat_t)
		a := atim(st)
		at, mt := time.Unix(a.Unix()), fi.ModTime()
		if atime != k32 {
			at = time.Unix(int64(atime), 0)
		}
		if mtime != k32 {
			mt = time.Unix(int64(mtime), 0)
		}
		if err := f.root.Chtimes(f.path, at, mt); err != nil {
			return err
		}
	}
	if rename {
		np := path.Join(path.Dir(f.path), name)
		if err := f.root.Rename(f.path, np); err != nil {
			return err
		}
		// Other fids of the old name keep it: the kernel walks
		// again from the directory.
		f.path = np
	}
	if mode == k32 && length == k64 && atime == k32 && mtime == k32 && name == "" && f.f != nil {
		return f.f.Sync()
	}
	return nil
}
