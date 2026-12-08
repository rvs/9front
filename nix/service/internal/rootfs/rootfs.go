// Package rootfs serves a directory over 9P (package ninep) through an
// os.Root, so that nothing outside the directory is reachable, whatever
// symlinks the tree holds: the tree is a pull request's.
//
// Symlinks inside the tree are followed, so that a client without
// symlinks (Plan 9) sees what they point to.  Owners cannot change, and
// there are no symlinks, hard links, devices, locks or extended
// attributes to make.
package rootfs

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"bvflab/internal/ninep"
	"bvflab/internal/ninep/linux"
)

// FS is a served directory.  When the directory is a symlink, each
// attach serves its target at the time: the agent swaps the link to the
// next run's tree between boots.
type FS struct {
	dir string

	mu     sync.Mutex
	target string
	root   *os.Root
}

// New serves dir, which need not exist until the first attach.
func New(dir string) *FS { return &FS{dir: dir} }

// Close releases the directory; attached files stop working.
func (fs *FS) Close() error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.root == nil {
		return nil
	}
	err := fs.root.Close()
	fs.root, fs.target = nil, ""
	return err
}

// Attach implements ninep.Attacher.  Files of a tree served before stop
// working when the link has changed.
func (fs *FS) Attach() (ninep.File, error) {
	target, err := filepath.EvalSymlinks(fs.dir)
	if err != nil {
		return nil, errno(err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.root == nil || target != fs.target {
		r, err := os.OpenRoot(target)
		if err != nil {
			return nil, errno(err)
		}
		if fs.root != nil {
			fs.root.Close()
		}
		fs.root, fs.target = r, target
	}
	return &file{root: fs.root, path: "."}, nil
}

// file is a path below the root and, once opened, its open file.
type file struct {
	root *os.Root
	path string // slash-separated, relative to the root; "." is the root

	mu   sync.Mutex
	f    *os.File
	ents []os.DirEntry // the directory's entries, read at Readdir offset 0
}

// errno maps an error to one that ninep turns into an errno: os.Root
// refuses paths that escape it with an error of its own.
func errno(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	var e syscall.Errno
	if errors.As(err, &e) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrPermission) {
		return err
	}
	return linux.EACCES
}

func (f *file) child(name string) string { return path.Join(f.path, name) }

func (f *file) stat() (os.FileInfo, error) {
	f.mu.Lock()
	of := f.f
	f.mu.Unlock()
	if of != nil {
		return of.Stat()
	}
	return f.root.Stat(f.path)
}

func qidOf(fi os.FileInfo) ninep.QID {
	st := fi.Sys().(*syscall.Stat_t)
	return ninep.QID{
		Type:    ninep.ModeFromOS(fi.Mode()).QIDType(),
		Version: uint32(st.Mtim.Sec) ^ uint32(st.Mtim.Nsec) ^ uint32(st.Size),
		Path:    st.Ino,
	}
}

// Walk implements ninep.File.Walk.
func (f *file) Walk(names []string) ([]ninep.QID, ninep.File, error) {
	switch len(names) {
	case 0:
		return nil, &file{root: f.root, path: f.path}, nil
	case 1:
		p := f.child(names[0])
		fi, err := f.root.Stat(p)
		if err != nil {
			return nil, nil, errno(err)
		}
		return []ninep.QID{qidOf(fi)}, &file{root: f.root, path: p}, nil
	}
	return nil, nil, linux.EINVAL
}

// GetAttr implements ninep.File.GetAttr.
func (f *file) GetAttr(req ninep.AttrMask) (ninep.QID, ninep.AttrMask, ninep.Attr, error) {
	fi, err := f.stat()
	if err != nil {
		return ninep.QID{}, ninep.AttrMask{}, ninep.Attr{}, errno(err)
	}
	attr, valid := ninep.StatToAttr(fi.Sys().(*syscall.Stat_t), req)
	return qidOf(fi), valid, attr, nil
}

// SetAttr implements ninep.File.SetAttr.
func (f *file) SetAttr(valid ninep.SetAttrMask, attr ninep.SetAttr) error {
	if valid.UID || valid.GID {
		return linux.EPERM
	}
	r := f.root
	if valid.Permissions {
		if err := r.Chmod(f.path, os.FileMode(attr.Permissions&0777)); err != nil {
			return errno(err)
		}
	}
	if valid.Size {
		f.mu.Lock()
		of := f.f
		f.mu.Unlock()
		var err error
		if of != nil {
			err = of.Truncate(int64(attr.Size))
		} else if w, oerr := r.OpenFile(f.path, os.O_WRONLY, 0); oerr != nil {
			err = oerr
		} else {
			err = w.Truncate(int64(attr.Size))
			w.Close()
		}
		if err != nil {
			return errno(err)
		}
	}
	if valid.ATime || valid.MTime {
		fi, err := r.Stat(f.path)
		if err != nil {
			return errno(err)
		}
		st := fi.Sys().(*syscall.Stat_t)
		atime, mtime := time.Unix(st.Atim.Unix()), fi.ModTime()
		now := time.Now()
		if valid.ATime {
			atime = now
			if valid.ATimeNotSystemTime {
				atime = time.Unix(int64(attr.ATimeSeconds), int64(attr.ATimeNanoSeconds))
			}
		}
		if valid.MTime {
			mtime = now
			if valid.MTimeNotSystemTime {
				mtime = time.Unix(int64(attr.MTimeSeconds), int64(attr.MTimeNanoSeconds))
			}
		}
		if err := r.Chtimes(f.path, atime, mtime); err != nil {
			return errno(err)
		}
	}
	return nil
}

// Close implements ninep.File.Close.
func (f *file) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		return nil
	}
	err := f.f.Close()
	f.f = nil
	return err
}

func osFlags(flags ninep.OpenFlags) int {
	var fl int
	switch flags.Mode() {
	case ninep.WriteOnly:
		fl = os.O_WRONLY
	case ninep.ReadWrite:
		fl = os.O_RDWR
	default:
		fl = os.O_RDONLY
	}
	return fl | int(flags)&(syscall.O_TRUNC|syscall.O_EXCL)
}

// Open implements ninep.File.Open.
func (f *file) Open(flags ninep.OpenFlags) (ninep.QID, uint32, error) {
	of, err := f.root.OpenFile(f.path, osFlags(flags), 0)
	if err != nil {
		return ninep.QID{}, 0, errno(err)
	}
	fi, err := of.Stat()
	if err != nil {
		of.Close()
		return ninep.QID{}, 0, errno(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f != nil {
		of.Close()
		return ninep.QID{}, 0, linux.EBUSY
	}
	f.f = of
	return qidOf(fi), 0, nil
}

func (f *file) open() (*os.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		return nil, linux.EBADF
	}
	return f.f, nil
}

// ReadAt implements ninep.File.ReadAt.
func (f *file) ReadAt(p []byte, offset int64) (int, error) {
	of, err := f.open()
	if err != nil {
		return 0, err
	}
	n, err := of.ReadAt(p, offset)
	return n, errno(err)
}

// WriteAt implements ninep.File.WriteAt.
func (f *file) WriteAt(p []byte, offset int64) (int, error) {
	of, err := f.open()
	if err != nil {
		return 0, err
	}
	n, err := of.WriteAt(p, offset)
	return n, errno(err)
}

// FSync implements ninep.File.FSync.
func (f *file) FSync() error {
	of, err := f.open()
	if err != nil {
		return err
	}
	return errno(of.Sync())
}

// Create implements ninep.File.Create.
func (f *file) Create(name string, flags ninep.OpenFlags, perm ninep.FileMode, _ ninep.UID, _ ninep.GID) (ninep.File, ninep.QID, uint32, error) {
	p := f.child(name)
	mode := os.FileMode(perm & 0777)
	of, err := f.root.OpenFile(p, osFlags(flags)|os.O_CREATE, mode)
	if err != nil {
		return nil, ninep.QID{}, 0, errno(err)
	}
	// The mode is the client's, not narrowed by our umask.
	if err := of.Chmod(mode); err != nil {
		of.Close()
		return nil, ninep.QID{}, 0, errno(err)
	}
	fi, err := of.Stat()
	if err != nil {
		of.Close()
		return nil, ninep.QID{}, 0, errno(err)
	}
	return &file{root: f.root, path: p, f: of}, qidOf(fi), 0, nil
}

// Mkdir implements ninep.File.Mkdir.
func (f *file) Mkdir(name string, perm ninep.FileMode, _ ninep.UID, _ ninep.GID) (ninep.QID, error) {
	p := f.child(name)
	mode := os.FileMode(perm & 0777)
	if err := f.root.Mkdir(p, mode); err != nil {
		return ninep.QID{}, errno(err)
	}
	// The mode is the client's, not narrowed by our umask.
	if err := f.root.Chmod(p, mode); err != nil {
		return ninep.QID{}, errno(err)
	}
	fi, err := f.root.Stat(p)
	if err != nil {
		return ninep.QID{}, errno(err)
	}
	return qidOf(fi), nil
}

// RenameAt implements ninep.File.RenameAt.
func (f *file) RenameAt(oldName string, newDir ninep.File, newName string) error {
	nd, ok := newDir.(*file)
	if !ok || nd.root != f.root {
		return linux.EXDEV
	}
	return errno(f.root.Rename(f.child(oldName), nd.child(newName)))
}

// Renamed implements ninep.File.Renamed.
func (f *file) Renamed(newDir ninep.File, newName string) {
	if nd, ok := newDir.(*file); ok {
		f.path = nd.child(newName)
	}
}

// UnlinkAt implements ninep.File.UnlinkAt; files and empty directories
// alike, as 9P2000's remove.
func (f *file) UnlinkAt(name string, _ uint32) error {
	return errno(f.root.Remove(f.child(name)))
}

// Readdir implements ninep.File.Readdir.  Offsets count entries; the
// directory is read again at offset 0.
func (f *file) Readdir(offset uint64, count uint32) (ninep.Dirents, error) {
	of, err := f.open()
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if offset == 0 || f.ents == nil {
		if _, err := of.Seek(0, io.SeekStart); err != nil {
			return nil, errno(err)
		}
		ents, err := of.ReadDir(-1)
		if err != nil {
			return nil, errno(err)
		}
		f.ents = ents
	}
	var out ninep.Dirents
	size := 0
	for i := offset; i < uint64(len(f.ents)); i++ {
		e := f.ents[i]
		if size += 24 + len(e.Name()); size > int(count) && len(out) > 0 {
			break
		}
		fi, err := e.Info()
		if err != nil {
			continue // gone since
		}
		q := qidOf(fi)
		out = append(out, ninep.Dirent{QID: q, Offset: i + 1, Type: q.Type, Name: e.Name()})
	}
	return out, nil
}

// The rest is not supported.

func (*file) StatFS() (ninep.FSStat, error) { return ninep.FSStat{}, linux.ENOSYS }
func (*file) SetXattr(string, []byte, ninep.XattrFlags) error {
	return linux.ENOSYS
}
func (*file) GetXattr(string) ([]byte, error) { return nil, linux.ENOSYS }
func (*file) ListXattrs() ([]string, error)   { return nil, linux.ENOSYS }
func (*file) RemoveXattr(string) error        { return linux.ENOSYS }
func (*file) Readlink() (string, error)       { return "", linux.ENOSYS }
func (*file) Rename(ninep.File, string) error { return linux.ENOSYS }
func (*file) Link(ninep.File, string) error   { return linux.ENOSYS }
func (*file) Symlink(string, string, ninep.UID, ninep.GID) (ninep.QID, error) {
	return ninep.QID{}, linux.ENOSYS
}
func (*file) Mknod(string, ninep.FileMode, uint32, uint32, ninep.UID, ninep.GID) (ninep.QID, error) {
	return ninep.QID{}, linux.ENOSYS
}
func (*file) Lock(int, ninep.LockType, ninep.LockFlags, uint64, uint64, string) (ninep.LockStatus, error) {
	return 0, linux.ENOSYS
}
