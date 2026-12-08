// bvf-lab: plain 9P2000, the dialect of Plan 9 and 9front kernels, next
// to upstream's 9P2000.L.  Original to bvf-lab, not from upstream.
//
// The 9P2000 messages that differ from 9P2000.L (Tauth, Tattach,
// Rerror, Topen, Tcreate, Tstat, Twstat) have their own registry; the
// rest are shared, and their handlers branch on the dialect where the
// semantics differ: walks may climb with ".." and stop early, reads of
// directories return stat records, and errors are strings.

package ninep

import (
	"errors"
	"fmt"
	"io"
	"os/user"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"

	"bvflab/internal/ninep/linux"
)

// Message types of 9P2000 that 9P2000.L does not have; see fcall(2).
const (
	msgRerror  msgType = 107
	msgTopen   msgType = 112
	msgRopen   msgType = 113
	msgTcreate msgType = 114
	msgRcreate msgType = 115
	msgTstat   msgType = 124
	msgRstat   msgType = 125
	msgTwstat  msgType = 126
	msgRwstat  msgType = 127
)

// Open modes and permission bits of 9P2000; see open(5), stat(5).
const (
	plan9OREAD   = 0
	plan9OWRITE  = 1
	plan9ORDWR   = 2
	plan9OEXEC   = 3
	plan9OTRUNC  = 0x10
	plan9ORCLOSE = 0x40

	plan9DMDIR    = 0x80000000
	plan9DMAPPEND = 0x40000000
	plan9DMEXCL   = 0x20000000
	plan9DMTMP    = 0x04000000

	// maxWalkElements is MAXWELEM of fcall(2).
	maxWalkElements = 16
	// ioHeaderSize is IOHDRSZ of fcall(2): the overhead of Rread and Twrite.
	ioHeaderSize = 24
)

// msg9P2000Registry indexes the 9P2000 message factories by type.
var msg9P2000Registry registry

func init() {
	r := &msg9P2000Registry
	r.register(msgTversion, func() message { return &tversion{} })
	r.register(msgRversion, func() message { return &rversion{} })
	r.register(msgTauth, func() message { return &t9auth{} })
	r.register(msgTattach, func() message { return &t9attach{} })
	r.register(msgRattach, func() message { return &rattach{} })
	r.register(msgRerror, func() message { return &rerror{} })
	r.register(msgTflush, func() message { return &tflush{} })
	r.register(msgRflush, func() message { return &rflush{} })
	r.register(msgTwalk, func() message { return &twalk{} })
	r.register(msgRwalk, func() message { return &rwalk{} })
	r.register(msgTopen, func() message { return &topen{} })
	r.register(msgRopen, func() message { return &ropen{} })
	r.register(msgTcreate, func() message { return &tcreate{} })
	r.register(msgRcreate, func() message { return &rcreate{} })
	r.register(msgTread, func() message { return &tread{} })
	r.register(msgRread, func() message { return &rread{} })
	r.register(msgTwrite, func() message { return &twrite{} })
	r.register(msgRwrite, func() message { return &rwrite{} })
	r.register(msgTclunk, func() message { return &tclunk{} })
	r.register(msgRclunk, func() message { return &rclunk{} })
	r.register(msgTremove, func() message { return &tremove{} })
	r.register(msgRremove, func() message { return &rremove{} })
	r.register(msgTstat, func() message { return &tstat{} })
	r.register(msgRstat, func() message { return &rstat{} })
	r.register(msgTwstat, func() message { return &twstat{} })
	r.register(msgRwstat, func() message { return &rwstat{} })
}

// Dir is a 9P2000 stat record; see stat(5).
type Dir struct {
	Type   uint16
	Dev    uint32
	QID    QID
	Mode   uint32
	Atime  uint32
	Mtime  uint32
	Length uint64
	Name   string
	UID    string
	GID    string
	MUID   string
}

// size is the record's size, not counting its own size field.
func (d *Dir) size() int {
	return 2 + 4 + 13 + 4 + 4 + 4 + 8 + 4*2 + len(d.Name) + len(d.UID) + len(d.GID) + len(d.MUID)
}

func (d *Dir) encode(b *buffer) {
	b.Write16(uint16(d.size()))
	b.Write16(d.Type)
	b.Write32(d.Dev)
	d.QID.encode(b)
	b.Write32(d.Mode)
	b.Write32(d.Atime)
	b.Write32(d.Mtime)
	b.Write64(d.Length)
	b.WriteString(d.Name)
	b.WriteString(d.UID)
	b.WriteString(d.GID)
	b.WriteString(d.MUID)
}

func (d *Dir) decode(b *buffer) {
	n := int(b.Read16())
	start := len(b.data)
	d.Type = b.Read16()
	d.Dev = b.Read32()
	d.QID.decode(b)
	d.Mode = b.Read32()
	d.Atime = b.Read32()
	d.Mtime = b.Read32()
	d.Length = b.Read64()
	d.Name = b.ReadString()
	d.UID = b.ReadString()
	d.GID = b.ReadString()
	d.MUID = b.ReadString()
	if !b.isOverrun() && start-len(b.data) != n {
		b.markOverrun()
	}
}

func (d Dir) String() string {
	return fmt.Sprintf("Dir{%q QID: %v Mode: %#o Length: %d UID: %s GID: %s}", d.Name, d.QID, d.Mode, d.Length, d.UID, d.GID)
}

// t9auth is a 9P2000 auth request: afid[4] uname[s] aname[s].
type t9auth struct {
	afid            fid
	UserName, AName string
}

func (t *t9auth) decode(b *buffer) {
	t.afid, t.UserName, t.AName = b.ReadFID(), b.ReadString(), b.ReadString()
}
func (t *t9auth) encode(b *buffer) {
	b.WriteFID(t.afid)
	b.WriteString(t.UserName)
	b.WriteString(t.AName)
}
func (*t9auth) typ() msgType { return msgTauth }
func (t *t9auth) String() string {
	return fmt.Sprintf("Tauth{AFID: %d, UserName: %s, AName: %s}", t.afid, t.UserName, t.AName)
}

// t9attach is a 9P2000 attach request: fid[4] afid[4] uname[s] aname[s].
type t9attach struct {
	fid, afid       fid
	UserName, AName string
}

func (t *t9attach) decode(b *buffer) {
	t.fid, t.afid, t.UserName, t.AName = b.ReadFID(), b.ReadFID(), b.ReadString(), b.ReadString()
}
func (t *t9attach) encode(b *buffer) {
	b.WriteFID(t.fid)
	b.WriteFID(t.afid)
	b.WriteString(t.UserName)
	b.WriteString(t.AName)
}
func (*t9attach) typ() msgType { return msgTattach }
func (t *t9attach) String() string {
	return fmt.Sprintf("Tattach{FID: %d, AFID: %d, UserName: %s, AName: %s}", t.fid, t.afid, t.UserName, t.AName)
}

// rerror is a 9P2000 error: ename[s].
type rerror struct {
	Ename string
}

func (r *rerror) decode(b *buffer) { r.Ename = b.ReadString() }
func (r *rerror) encode(b *buffer) { b.WriteString(r.Ename) }
func (*rerror) typ() msgType       { return msgRerror }
func (r *rerror) String() string   { return fmt.Sprintf("Rerror{%s}", r.Ename) }

// topen is fid[4] mode[1].
type topen struct {
	fid  fid
	Mode uint8
}

func (t *topen) decode(b *buffer) { t.fid, t.Mode = b.ReadFID(), b.Read8() }
func (t *topen) encode(b *buffer) { b.WriteFID(t.fid); b.Write8(t.Mode) }
func (*topen) typ() msgType       { return msgTopen }
func (t *topen) String() string   { return fmt.Sprintf("Topen{FID: %d, Mode: %#x}", t.fid, t.Mode) }

// ropen is qid[13] iounit[4]; so is rcreate.
type ropen struct {
	QID    QID
	IoUnit uint32
}

func (r *ropen) decode(b *buffer) { r.QID.decode(b); r.IoUnit = b.Read32() }
func (r *ropen) encode(b *buffer) { r.QID.encode(b); b.Write32(r.IoUnit) }
func (*ropen) typ() msgType       { return msgRopen }
func (r *ropen) String() string   { return fmt.Sprintf("Ropen{QID: %v, IoUnit: %d}", r.QID, r.IoUnit) }

// tcreate is fid[4] name[s] perm[4] mode[1].
type tcreate struct {
	fid  fid
	Name string
	Perm uint32
	Mode uint8
}

func (t *tcreate) decode(b *buffer) {
	t.fid, t.Name, t.Perm, t.Mode = b.ReadFID(), b.ReadString(), b.Read32(), b.Read8()
}
func (t *tcreate) encode(b *buffer) {
	b.WriteFID(t.fid)
	b.WriteString(t.Name)
	b.Write32(t.Perm)
	b.Write8(t.Mode)
}
func (*tcreate) typ() msgType { return msgTcreate }
func (t *tcreate) String() string {
	return fmt.Sprintf("Tcreate{FID: %d, Name: %s, Perm: %#o, Mode: %#x}", t.fid, t.Name, t.Perm, t.Mode)
}

type rcreate struct{ ropen }

func (*rcreate) typ() msgType { return msgRcreate }
func (r *rcreate) String() string {
	return fmt.Sprintf("Rcreate{QID: %v, IoUnit: %d}", r.QID, r.IoUnit)
}

// tstat is fid[4].
type tstat struct{ fid fid }

func (t *tstat) decode(b *buffer) { t.fid = b.ReadFID() }
func (t *tstat) encode(b *buffer) { b.WriteFID(t.fid) }
func (*tstat) typ() msgType       { return msgTstat }
func (t *tstat) String() string   { return fmt.Sprintf("Tstat{FID: %d}", t.fid) }

// rstat is nstat[2] stat[n]; the record has its own size too.
type rstat struct{ Dir Dir }

func (r *rstat) decode(b *buffer) { b.Read16(); r.Dir.decode(b) }
func (r *rstat) encode(b *buffer) { b.Write16(uint16(r.Dir.size() + 2)); r.Dir.encode(b) }
func (*rstat) typ() msgType       { return msgRstat }
func (r *rstat) String() string   { return fmt.Sprintf("Rstat{%v}", r.Dir) }

// twstat is fid[4] nstat[2] stat[n].
type twstat struct {
	fid fid
	Dir Dir
}

func (t *twstat) decode(b *buffer) { t.fid = b.ReadFID(); b.Read16(); t.Dir.decode(b) }
func (t *twstat) encode(b *buffer) {
	b.WriteFID(t.fid)
	b.Write16(uint16(t.Dir.size() + 2))
	t.Dir.encode(b)
}
func (*twstat) typ() msgType     { return msgTwstat }
func (t *twstat) String() string { return fmt.Sprintf("Twstat{FID: %d, %v}", t.fid, t.Dir) }

type rwstat struct{}

func (*rwstat) decode(*buffer) {}
func (*rwstat) encode(*buffer) {}
func (*rwstat) typ() msgType   { return msgRwstat }
func (*rwstat) String() string { return "Rwstat{}" }

// plan9Errors are the usual Plan 9 wordings, which some programs match.
var plan9Errors = map[linux.Errno]string{
	linux.ENOENT:       "file does not exist",
	linux.EEXIST:       "file already exists",
	linux.EACCES:       "permission denied",
	linux.EPERM:        "permission denied",
	linux.EISDIR:       "is a directory",
	linux.ENOTDIR:      "not a directory",
	linux.ENOTEMPTY:    "directory not empty",
	linux.EBADF:        "unknown fid",
	linux.ENOSPC:       "file system full",
	linux.EROFS:        "read only file system",
	linux.EBUSY:        "file in use",
	linux.EINVAL:       "bad use of fid",
	linux.ENOSYS:       "operation not supported",
	linux.ENAMETOOLONG: "file name too long",
}

// plan9Error is the Rerror for a handler's Rlerror.
func plan9Error(r *rlerror) *rerror {
	e := linux.Errno(r.Error)
	if s, ok := plan9Errors[e]; ok {
		return &rerror{Ename: s}
	}
	return &rerror{Ename: e.Error()}
}

// is9P2000 reports whether the connection speaks plain 9P2000.
func (cs *connState) is9P2000() bool {
	return cs.version() == version9P2000
}

func (cs *connState) version() baseVersion {
	v, _ := cs.dialect.Load().(baseVersion)
	return v
}

func (cs *connState) registry() *registry {
	if cs.is9P2000() {
		return &msg9P2000Registry
	}
	return &msgDotLRegistry
}

// errorMessage is the error message of the connection's dialect.
func (cs *connState) errorMessage(err error) message {
	r := newErr(err)
	if cs.is9P2000() {
		return plan9Error(r)
	}
	return r
}

// handle implements handler.handle.
func (t *t9auth) handle(cs *connState) message {
	return &rerror{Ename: "authentication not required"}
}

// handle implements handler.handle.
func (t *t9attach) handle(cs *connState) message {
	if t.afid != noFID {
		return &rerror{Ename: "authentication not required"}
	}
	return attach(cs, t.fid, t.AName)
}

// walk9 is a 9P2000 walk: ".." climbs, stopping at the root, and a
// walk that fails after the first element returns the QIDs so far
// without assigning newfid; see walk(5).
func (t *twalk) walk9(cs *connState) message {
	if len(t.Names) > maxWalkElements {
		return newErr(linux.E2BIG)
	}
	ref, ok := cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	defer ref.DecRef()
	if ref.opened {
		return newErr(linux.EBUSY)
	}
	if t.newFID != t.fid {
		if other, ok := cs.LookupFID(t.newFID); ok {
			other.DecRef()
			return newErr(linux.EBADF)
		}
	}

	// Each step holds one reference to cur.
	_, cur, _, _, err := doWalk(cs, ref, nil)
	if err != nil {
		return newErr(err)
	}
	var qids []QID
	for i, name := range t.Names {
		var next *fidRef
		var q []QID
		if name == ".." {
			next, q, err = walkUp(cs, cur)
		} else {
			q, next, _, _, err = doWalk(cs, cur, []string{name})
		}
		cur.DecRef()
		if err != nil {
			if i == 0 {
				return newErr(err)
			}
			return &rwalk{QIDs: qids}
		}
		qids = append(qids, q...)
		cur = next
	}
	cs.InsertFID(t.newFID, cur)
	cur.DecRef()
	return &rwalk{QIDs: qids}
}

// walkUp returns a new reference to ref's parent, or to ref itself at
// the root, and its QID.
func walkUp(cs *connState, ref *fidRef) (*fidRef, []QID, error) {
	up := ref.maybeParent()
	_, newRef, _, _, err := doWalk(cs, up, nil)
	if err != nil {
		return nil, nil, err
	}
	qid, _, _, err := newRef.file.GetAttr(AttrMask{Mode: true})
	if err != nil {
		newRef.DecRef()
		return nil, nil, err
	}
	return newRef, []QID{qid}, nil
}

// openFlags maps a 9P2000 open mode to OpenFlags with Linux's O_TRUNC.
func openFlags(mode uint8) OpenFlags {
	var f OpenFlags
	switch mode & 3 {
	case plan9OWRITE:
		f = WriteOnly
	case plan9ORDWR:
		f = ReadWrite
	default: // OREAD, OEXEC
		f = ReadOnly
	}
	if mode&plan9OTRUNC != 0 {
		f |= OpenFlags(syscall.O_TRUNC)
	}
	return f
}

// handle implements handler.handle.
func (t *topen) handle(cs *connState) message {
	ref, ok := cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	defer ref.DecRef()

	flags := openFlags(t.Mode)
	var qid QID
	if err := ref.safelyRead(func() (err error) {
		if ref.isDeleted() {
			return linux.ENOENT
		}
		if ref.opened || !CanOpen(ref.mode) {
			return linux.EBUSY
		}
		if ref.mode.IsDir() && (flags != ReadOnly || t.Mode&plan9ORCLOSE != 0) {
			return linux.EISDIR
		}
		qid, _, err = ref.file.Open(flags)
		return err
	}); err != nil {
		return newErr(err)
	}
	ref.opened = true
	ref.openFlags = flags
	ref.removeOnClunk = t.Mode&plan9ORCLOSE != 0
	return &ropen{QID: qid, IoUnit: cs.ioUnit()}
}

// ioUnit is the most a single read or write moves.
func (cs *connState) ioUnit() uint32 {
	return atomic.LoadUint32(&cs.messageSize) - ioHeaderSize
}

// handle implements handler.handle.
func (t *tcreate) handle(cs *connState) message {
	// DMTMP only tells backups to skip the file; 9front's compilers set
	// it.  Append-only and exclusive-use files are not supported.
	t.Perm &^= plan9DMTMP
	if t.Perm&^(plan9DMDIR|0777) != 0 {
		return newErr(linux.EINVAL)
	}
	// "The created file's permissions are ... the permissions of the
	// directory": perm & (~0666 | dir.perm & 0666), with 0777 for
	// directories; see open(5).
	ref, ok := cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	var dirPerm uint32
	err := ref.safelyRead(func() error {
		_, _, attr, err := ref.file.GetAttr(AttrMask{Mode: true})
		dirPerm = uint32(attr.Mode.Permissions())
		return err
	})
	ref.DecRef()
	if err != nil {
		return newErr(err)
	}
	if t.Perm&plan9DMDIR == 0 {
		t.Perm &= ^uint32(0666) | dirPerm&0666
	} else {
		t.Perm &= ^uint32(0777) | dirPerm&0777
	}

	if t.Perm&plan9DMDIR == 0 {
		lc := &tlcreate{fid: t.fid, Name: t.Name, Permissions: FileMode(t.Perm & 0777),
			OpenFlags: openFlags(t.Mode) | OpenFlags(syscall.O_EXCL), GID: NoGID}
		r, err := lc.do(cs, NoUID)
		if err != nil {
			return newErr(err)
		}
		if ref, ok := cs.LookupFID(t.fid); ok {
			ref.removeOnClunk = t.Mode&plan9ORCLOSE != 0
			ref.DecRef()
		}
		return &rcreate{ropen{QID: r.QID, IoUnit: cs.ioUnit()}}
	}

	// A directory: make it, then the fid becomes it, open for reading.
	if t.Mode&3 != plan9OREAD && t.Mode&3 != plan9OEXEC || t.Mode&plan9OTRUNC != 0 {
		return newErr(linux.EISDIR)
	}
	if err := checkSafeName(t.Name); err != nil {
		return newErr(err)
	}
	ref, ok = cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	defer ref.DecRef()
	if ref.opened || !ref.mode.IsDir() {
		return newErr(linux.EINVAL)
	}
	if err := ref.safelyWrite(func() error {
		if ref.isDeleted() {
			return linux.ENOENT
		}
		_, err := ref.file.Mkdir(t.Name, FileMode(t.Perm&0777), NoUID, NoGID)
		return err
	}); err != nil {
		return newErr(err)
	}
	qids, newRef, _, _, err := doWalk(cs, ref, []string{t.Name})
	if err != nil {
		return newErr(err)
	}
	defer newRef.DecRef()
	if _, _, err := newRef.file.Open(ReadOnly); err != nil {
		return newErr(err)
	}
	newRef.opened = true
	newRef.openFlags = ReadOnly
	cs.InsertFID(t.fid, newRef)
	return &rcreate{ropen{QID: qids[0], IoUnit: cs.ioUnit()}}
}

// Users names the owners of files; by default from the user database,
// else as numbers.
type Users func(uid UID, gid GID) (user, group string)

func lookupUsers() Users {
	var mu sync.Mutex
	users, groups := map[UID]string{}, map[GID]string{}
	return func(uid UID, gid GID) (string, string) {
		mu.Lock()
		defer mu.Unlock()
		u, ok := users[uid]
		if !ok {
			u = strconv.FormatUint(uint64(uid), 10)
			if x, err := user.LookupId(u); err == nil {
				u = x.Username
			}
			users[uid] = u
		}
		g, ok := groups[gid]
		if !ok {
			g = strconv.FormatUint(uint64(gid), 10)
			if x, err := user.LookupGroupId(g); err == nil {
				g = x.Name
			}
			groups[gid] = g
		}
		return u, g
	}
}

// dirOf is the stat record of file named name.
func (cs *connState) dirOf(file File, name string) (Dir, error) {
	qid, valid, attr, err := file.GetAttr(AttrMaskAll)
	if err != nil {
		return Dir{}, err
	}
	if !valid.Mode {
		return Dir{}, linux.EIO
	}
	d := Dir{QID: qid, Name: name, Mode: uint32(attr.Mode.Permissions() & 0777),
		Atime: uint32(attr.ATimeSeconds), Mtime: uint32(attr.MTimeSeconds), Length: attr.Size}
	if attr.Mode.IsDir() {
		d.Mode |= plan9DMDIR
		d.Length = 0
	}
	d.UID, d.GID = cs.server.users(attr.UID, attr.GID)
	d.MUID = d.UID
	return d, nil
}

// nameOf is the name of ref in its directory; "/" for the root.
//
// Precondition: called via safelyRead, safelyWrite or safelyGlobal.
func nameOf(ref *fidRef) string {
	if ref.hasParent() { // that is, ref is the root
		return "/"
	}
	return ref.parent.pathNode.nameFor(ref)
}

// handle implements handler.handle.
func (t *tstat) handle(cs *connState) message {
	ref, ok := cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	defer ref.DecRef()
	var d Dir
	if err := ref.safelyRead(func() (err error) {
		if ref.isDeleted() {
			return linux.ENOENT
		}
		d, err = cs.dirOf(ref.file, nameOf(ref))
		return err
	}); err != nil {
		return newErr(err)
	}
	return &rstat{Dir: d}
}

// handle implements handler.handle.
//
// Supported: renaming within the directory, length, permissions, times,
// and the all-"don't touch" sync.  Owners cannot change; muid is
// ignored, as Linux sets it to its user when renaming.
func (t *twstat) handle(cs *connState) message {
	ref, ok := cs.LookupFID(t.fid)
	if !ok {
		return newErr(linux.EBADF)
	}
	defer ref.DecRef()

	const keep32, keep64 = ^uint32(0), ^uint64(0)
	d := t.Dir
	var cur Dir
	if err := ref.safelyRead(func() (err error) {
		if ref.isDeleted() {
			return linux.ENOENT
		}
		cur, err = cs.dirOf(ref.file, nameOf(ref))
		return err
	}); err != nil {
		return newErr(err)
	}
	if d.Type != ^uint16(0) && d.Type != cur.Type || d.Dev != keep32 && d.Dev != cur.Dev ||
		d.QID.Type != QIDType(0xff) && d.QID.Type != cur.QID.Type ||
		d.UID != "" && d.UID != cur.UID || d.GID != "" && d.GID != cur.GID {
		return newErr(linux.EPERM)
	}
	if d.Mode != keep32 && d.Mode&plan9DMDIR != cur.Mode&plan9DMDIR || d.Mode != keep32 && d.Mode&^(plan9DMDIR|0777) != 0 {
		return newErr(linux.EINVAL)
	}
	if d.Length != keep64 && cur.Mode&plan9DMDIR != 0 && d.Length != 0 {
		return newErr(linux.EISDIR)
	}

	var mask SetAttrMask
	var sa SetAttr
	if d.Mode != keep32 {
		mask.Permissions, sa.Permissions = true, FileMode(d.Mode&0777)
	}
	if d.Length != keep64 && cur.Mode&plan9DMDIR == 0 {
		mask.Size, sa.Size = true, d.Length
	}
	if d.Mtime != keep32 {
		mask.MTime, mask.MTimeNotSystemTime, sa.MTimeSeconds = true, true, uint64(d.Mtime)
	}
	if d.Atime != keep32 {
		mask.ATime, mask.ATimeNotSystemTime, sa.ATimeSeconds = true, true, uint64(d.Atime)
	}
	if mask != (SetAttrMask{}) {
		if err := ref.safelyWrite(func() error { return ref.file.SetAttr(mask, sa) }); err != nil {
			return newErr(err)
		}
	}
	if d.Name != "" && d.Name != cur.Name {
		if err := rename9(ref, d.Name); err != nil {
			return newErr(err)
		}
	}
	if mask == (SetAttrMask{}) && d.Name == "" && ref.opened {
		if err := ref.safelyRead(func() error { return ref.file.FSync() }); err != nil && !errors.Is(err, linux.ENOSYS) {
			return newErr(err)
		}
	}
	return &rwstat{}
}

// rename9 renames ref within its directory, as trename does.
func rename9(ref *fidRef, name string) error {
	if err := checkSafeName(name); err != nil {
		return err
	}
	return ref.safelyGlobal(func() error {
		if ref.hasParent() || ref.isDeleted() {
			return linux.EINVAL
		}
		dir := ref.parent
		old := dir.pathNode.nameFor(ref)
		if err := dir.file.RenameAt(old, dir.file, name); err != nil {
			return err
		}
		dir.renameChildTo(old, dir, name)
		return nil
	})
}

// dirReader is the state of reading an open directory with 9P2000:
// stat records are produced in order, and each read must start where
// the last one ended, or at 0 to start again.
type dirReader struct {
	mu      sync.Mutex
	offset  uint64   // where the next read must start
	cookie  uint64   // Readdir offset of the next entries
	pending [][]byte // encoded records not yet returned
	done    bool
}

// readDir9 answers a read of an open directory with stat records.
func (cs *connState) readDir9(ref *fidRef, offset uint64, count uint32) message {
	dr := &ref.dir
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if offset == 0 {
		dr.offset, dr.cookie, dr.pending, dr.done = 0, 0, nil, false
	} else if offset != dr.offset {
		return &rerror{Ename: "bad offset in directory read"}
	}
	var out []byte
	err := ref.safelyRead(func() error {
		for {
			if len(dr.pending) == 0 {
				if dr.done {
					return nil
				}
				if err := cs.fillDir(ref, dr); err != nil {
					return err
				}
				continue
			}
			rec := dr.pending[0]
			if len(out)+len(rec) > int(count) {
				if len(out) == 0 {
					return linux.EINVAL // count too small for one record
				}
				return nil
			}
			out = append(out, rec...)
			dr.pending = dr.pending[1:]
		}
	})
	if err != nil {
		return newErr(err)
	}
	dr.offset += uint64(len(out))
	return &rread{Data: out}
}

// fillDir reads the next directory entries into dr.pending; entries
// that cannot be stat'ed, such as dangling symlinks, are left out.
//
// Precondition: called via safelyRead.
func (cs *connState) fillDir(ref *fidRef, dr *dirReader) error {
	ents, err := ref.file.Readdir(dr.cookie, 64*1024)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(ents) == 0 {
		dr.done = true
		return nil
	}
	for _, e := range ents {
		dr.cookie = e.Offset
		if e.Name == "." || e.Name == ".." {
			continue
		}
		_, f, err := ref.file.Walk([]string{e.Name})
		if err != nil {
			continue
		}
		d, err := cs.dirOf(f, e.Name)
		f.Close()
		if err != nil {
			continue
		}
		var b buffer
		d.encode(&b)
		dr.pending = append(dr.pending, b.data)
	}
	return nil
}
