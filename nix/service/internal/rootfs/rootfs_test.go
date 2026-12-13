package rootfs

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// tree makes a directory with files: names ending in / are directories,
// "name -> target" are symlinks.
func tree(t *testing.T, files ...string) string {
	t.Helper()
	d := t.TempDir()
	for _, f := range files {
		p := filepath.Join(d, f)
		switch {
		case strings.HasSuffix(f, "/"):
			if err := os.MkdirAll(p, 0755); err != nil {
				t.Fatal(err)
			}
		case strings.Contains(f, " -> "):
			name, target, _ := strings.Cut(f, " -> ")
			if err := os.Symlink(target, filepath.Join(d, name)); err != nil {
				t.Fatal(err)
			}
		default:
			name, content, _ := strings.Cut(f, "=")
			if err := os.WriteFile(filepath.Join(d, name), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return d
}

func serve(t *testing.T, dir string) *client {
	t.Helper()
	fs := New(dir)
	t.Cleanup(func() { fs.Close() })
	c := dial(t, fs)
	c.attach()
	return c
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVersion(t *testing.T) {
	c := dial(t, New(t.TempDir()))
	for _, tc := range []struct{ in, out string }{
		{"9P2000", "9P2000"},
		{"9P2000.u", "9P2000"},  // we offer the base protocol
		{"9P2000.L", "unknown"}, // 9front speaks only 9P2000
		{"9P1999", "unknown"},
	} {
		if _, v := c.version(8192, tc.in); v != tc.out {
			t.Errorf("Tversion %q: %q, want %q", tc.in, v, tc.out)
		}
	}
	if m, _ := c.version(1<<30, "9P2000"); m > 4<<20 {
		t.Errorf("msize %d not clamped", m)
	}
}

func TestLogfTellsEachRequestAndItsAnswer(t *testing.T) {
	fs := New(tree(t, "a/"))
	var mu sync.Mutex
	var lines []string
	fs.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	c := dial(t, fs)
	c.attach()
	c.walk(0, 1, "a")
	c.fail(twalk, walkMsg(0, 2, "none"))
	c.clunk(1)
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		`Tversion tag 1 ["9P2000"]: ok`,
		`Tattach tag 1 []: ok`, // the names are not read
		`Twalk tag 1 ["a"]: ok`,
		`Twalk tag 1 ["none"]: file does not exist`,
		`Tclunk tag 1 []: ok`,
	}
	if got := strings.Join(lines, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("log:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

func TestAuthIsNotRequired(t *testing.T) {
	c := dial(t, New(t.TempDir()))
	c.version(8192, "9P2000")
	if e := c.fail(tauth, enc{}.u32(1).s("glenda").s("")); !strings.Contains(e, "authentication not required") {
		t.Errorf("Tauth: %q", e)
	}
	if e := c.fail(tattach, enc{}.u32(0).u32(1).s("glenda").s("")); e == "" {
		t.Error("attach with an afid succeeded")
	}
}

func TestReadFiles(t *testing.T) {
	c := serve(t, tree(t, "rc/", "rc/bin/", "rc/bin/termrc=echo hi\n"))
	q := c.walk(0, 1, "rc", "bin", "termrc")
	if len(q) != 3 || q[0].typ != 0x80 || q[2].typ != 0 {
		t.Fatalf("walk QIDs %v", q)
	}
	_, iounit := c.open(1, oread)
	if iounit == 0 || iounit > c.msize-24 {
		t.Errorf("iounit %d with msize %d", iounit, c.msize)
	}
	if got := string(c.readAll(1)); got != "echo hi\n" {
		t.Errorf("read %q", got)
	}
	st := c.stat(1)
	if st.name != "termrc" || st.length != 8 || st.mode != 0644 || st.uid != "bvflab" || st.gid != "bvflab" {
		t.Errorf("stat %+v", st)
	}
	if root := c.stat(0); root.name != "/" || root.mode&dmdir == 0 || root.qid.typ != 0x80 {
		t.Errorf("root stat %+v", root)
	}
}

func TestReadsAreLimitedToTheIOUnit(t *testing.T) {
	big := strings.Repeat("x", 20000)
	c := serve(t, tree(t, "big="+big))
	c.walk(0, 1, "big")
	c.open(1, oread)
	if n := len(c.read(1, 0, 16384)); n > int(c.msize-24) {
		t.Errorf("read %d bytes with msize %d", n, c.msize)
	}
	if got := string(c.readAll(1)); got != big {
		t.Errorf("read %d bytes, want %d", len(got), len(big))
	}
}

func TestWalkDotDot(t *testing.T) {
	c := serve(t, tree(t, "a/", "a/b/", "x="))
	root := c.stat(0).qid
	a := c.walk(0, 1, "a")[0]
	if q := c.walk(1, 2, "b", ".."); len(q) != 2 || q[1] != a {
		t.Errorf("a/b/.. is %v, want %v", q, a)
	}
	if q := c.walk(1, 3, ".."); q[0] != root {
		t.Errorf("a/.. is %v, want the root %v", q, root)
	}
	// The root is its own parent: nothing above it is reachable.
	if q := c.walk(0, 4, "..", "..", "x"); len(q) != 3 || q[0] != root || q[1] != root {
		t.Errorf("/../../x walked %v", q)
	}
	if st := c.stat(4); st.name != "x" {
		t.Errorf("/../../x is %q", st.name)
	}
}

func TestPartialWalk(t *testing.T) {
	c := serve(t, tree(t, "a/"))
	if q := c.walk(0, 1, "a", "nope", "b"); len(q) != 1 {
		t.Errorf("walk a/nope/b returned %d QIDs, want 1", len(q))
	}
	// newfid was not made.
	c.fail(tstat, enc{}.u32(1))
	if e := c.fail(twalk, walkMsg(0, 1, "nope")); e != "file does not exist" {
		t.Errorf("walk to nothing: %q", e)
	}
	if e := c.fail(twalk, walkMsg(0, 1, strings.Split(strings.Repeat("a/", 17), "/")[:17]...)); e == "" {
		t.Error("walk of 17 names succeeded")
	}
}

func TestWalkCloneAndOpenFidsDoNotWalk(t *testing.T) {
	c := serve(t, tree(t, "a/"))
	if q := c.walk(0, 1); len(q) != 0 {
		t.Errorf("clone returned %v", q)
	}
	c.walk(1, 1, "a") // in place
	if st := c.stat(1); st.name != "a" {
		t.Errorf("walked in place to %q", st.name)
	}
	c.open(1, oread)
	c.fail(twalk, walkMsg(1, 2, ".."))
}

func TestSymlinksInsideAreFollowed(t *testing.T) {
	c := serve(t, tree(t, "lib/", "lib/ndb/", "lib/ndb/local=sys=bvf\n", "ndb -> lib/ndb", "up -> lib/../lib"))
	c.walk(0, 1, "ndb", "local")
	c.open(1, oread)
	if got := string(c.readAll(1)); got != "sys=bvf\n" {
		t.Errorf("read through the link %q", got)
	}
	if st := c.stat(1); st.qid.typ != 0 {
		t.Errorf("file through the link has type %#x", st.qid.typ)
	}
	if q := c.walk(0, 2, "up"); q[0].typ != 0x80 {
		t.Errorf("up is %v, want a directory", q)
	}
}

func TestNothingOutsideIsReachable(t *testing.T) {
	outside := tree(t, "secret=pem")
	c := serve(t, tree(t, "a/",
		"abs -> "+filepath.Join(outside, "secret"),
		"rel -> ../"+filepath.Base(outside)+"/secret",
		"a/deep -> ../../"+filepath.Base(outside),
		"etc -> /etc"))
	for _, path := range [][]string{{"abs"}, {"rel"}, {"a", "deep", "secret"}, {"etc", "passwd"}, {"..", "..", "etc"}} {
		_, d := c.rpc(twalk, walkMsg(0, 1, path...))
		// Either an error, or a partial walk that stays inside.
		if c.stat(0).name != "/" {
			t.Fatal("root moved")
		}
		if typ, _ := c.rpc(tstat, enc{}.u32(1)); typ != rerror {
			st := c.stat(1)
			if st.name == "secret" || st.name == "passwd" || st.name == "etc" {
				t.Errorf("walk %v reached %q", path, st.name)
			}
			c.clunk(1)
		}
		_ = d
	}
	// Listing the root shows the links that point out as nothing, not
	// what they point to.
	c.walk(0, 2)
	c.open(2, oread)
	ents := c.dirents(2, 8192)
	if _, ok := ents["a"]; !ok {
		t.Errorf("root lists %v, without a", ents)
	}
	for _, n := range []string{"abs", "rel", "etc"} {
		if e, ok := ents[n]; ok {
			t.Errorf("root lists %s as %+v", n, e)
		}
	}
}

func TestReadDirectories(t *testing.T) {
	var files []string
	for i := range 200 {
		files = append(files, "d/file-with-a-long-enough-name-"+strings.Repeat("x", i%7)+"-"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	c := serve(t, tree(t, append([]string{"d/", "d/sub/", "d/link -> sub"}, files...)...))
	c.walk(0, 1, "d")
	c.open(1, oread)
	ents := c.dirents(1, 1000) // several records per read, several reads
	if len(ents) != 202 {
		t.Errorf("listed %d entries, want 202", len(ents))
	}
	if e := ents["sub"]; e.mode&dmdir == 0 || e.qid.typ != 0x80 {
		t.Errorf("sub listed as %+v", e)
	}
	if e := ents["link"]; e.mode&dmdir == 0 {
		t.Errorf("link to a directory listed as %+v", e)
	}
	for n := range ents {
		if n == "." || n == ".." {
			t.Errorf("listed %q", n)
		}
	}
	// Reading again from 0 starts over; any other offset must continue.
	first := c.read(1, 0, 1000)
	if again := c.read(1, 0, 1000); !bytes.Equal(first, again) {
		t.Error("reading from 0 again gave other records")
	}
	c.fail(tread, enc{}.u32(1).u64(5).u32(1000))
	// A read too small for one record is an error, not a silent end.
	c.walk(0, 2, "d")
	c.open(2, oread)
	c.fail(tread, enc{}.u32(2).u64(0).u32(10))
}

func TestDirectoriesOpenOnlyForReading(t *testing.T) {
	c := serve(t, tree(t, "d/"))
	for _, mode := range []uint8{owrite, ordwr, oread | otrunc, oread | orclose} {
		c.walk(0, 1, "d")
		c.fail(topen, enc{}.u32(1).u8(mode))
		c.clunk(1)
	}
}

func TestCreateWriteAndTruncate(t *testing.T) {
	dir := tree(t, "tmp/", "old=0123456789")
	os.Chmod(filepath.Join(dir, "tmp"), 0775)
	c := serve(t, dir)
	c.walk(0, 1, "tmp")
	if q := c.create(1, "log", 0664, ordwr); q.typ != 0 {
		t.Errorf("created %v", q)
	}
	c.write(1, 0, "hello")
	c.write(1, 5, ", world")
	if got := string(c.readAll(1)); got != "hello, world" {
		t.Errorf("read back %q", got)
	}
	c.clunk(1)
	if got := content(t, filepath.Join(dir, "tmp/log")); got != "hello, world" {
		t.Errorf("file holds %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "tmp/log")); fi.Mode().Perm() != 0664 {
		t.Errorf("mode %v", fi.Mode())
	}

	c.walk(0, 2, "tmp")
	if e := c.fail(tcreate, enc{}.u32(2).s("log").u32(0644).u8(owrite)); e != "file already exists" {
		t.Errorf("create of an existing file: %q", e)
	}
	c.fail(tcreate, enc{}.u32(2).s("..").u32(0644).u8(owrite))
	c.fail(tcreate, enc{}.u32(2).s("a/b").u32(0644).u8(owrite))

	c.walk(0, 3, "old")
	c.open(3, owrite|otrunc)
	c.write(3, 0, "ab")
	c.clunk(3)
	if got := content(t, filepath.Join(dir, "old")); got != "ab" {
		t.Errorf("truncated file holds %q", got)
	}
}

func TestCreateDirectory(t *testing.T) {
	dir := tree(t)
	os.Chmod(dir, 0775)
	c := serve(t, dir)
	c.walk(0, 1)
	if q := c.create(1, "new", dmdir|0775, oread); q.typ != 0x80 {
		t.Errorf("created %v", q)
	}
	// The fid is the new directory, open for reading.
	if ents := c.dirents(1, 8192); len(ents) != 0 {
		t.Errorf("new directory lists %v", ents)
	}
	if fi, err := os.Stat(filepath.Join(dir, "new")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0775 {
		t.Errorf("made %v, %v", fi, err)
	}
	c.walk(0, 2)
	c.fail(tcreate, enc{}.u32(2).s("rw").u32(dmdir|0775).u8(ordwr))
}

func TestRemove(t *testing.T) {
	dir := tree(t, "f=", "full/", "full/x=", "empty/")
	c := serve(t, dir)
	for _, n := range []string{"f", "empty"} {
		c.walk(0, 1, n)
		c.remove(1)
		if _, err := os.Lstat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("%s still there: %v", n, err)
		}
	}
	c.walk(0, 1, "full")
	c.fail(tremove, enc{}.u32(1))
	// The fid is gone even so.
	c.fail(tstat, enc{}.u32(1))
	c.fail(tremove, enc{}.u32(0)) // the root
}

func TestRemoveOnClunk(t *testing.T) {
	dir := tree(t, "tmp/")
	c := serve(t, dir)
	c.walk(0, 1, "tmp")
	c.create(1, "scratch", 0600, ordwr|orclose)
	c.write(1, 0, "x")
	if _, err := os.Stat(filepath.Join(dir, "tmp/scratch")); err != nil {
		t.Fatal(err)
	}
	c.clunk(1)
	if _, err := os.Stat(filepath.Join(dir, "tmp/scratch")); !os.IsNotExist(err) {
		t.Errorf("scratch survived its clunk: %v", err)
	}
}

func TestWstat(t *testing.T) {
	dir := tree(t, "d/", "d/f=0123456789")
	c := serve(t, dir)
	c.walk(0, 1, "d", "f")

	w := keep()
	w.name = "g"
	c.wstat(1, w)
	if got := content(t, filepath.Join(dir, "d/g")); got != "0123456789" {
		t.Errorf("renamed file holds %q", got)
	}
	if st := c.stat(1); st.name != "g" {
		t.Errorf("fid names %q after the rename", st.name)
	}

	w = keep()
	w.length, w.mode, w.mtime = 4, 0600, 1000000000
	c.wstat(1, w)
	fi, err := os.Stat(filepath.Join(dir, "d/g"))
	if err != nil || fi.Size() != 4 || fi.Mode().Perm() != 0600 || fi.ModTime().Unix() != 1000000000 {
		t.Errorf("after wstat: %v, %v", fi, err)
	}

	c.wstat(1, keep()) // a sync

	// Linux renames with muid set to its user.
	w = keep()
	w.name, w.muid = "h", "glenda"
	c.wstat(1, w)
	w.name = "g"
	c.wstat(1, w)

	w = keep()
	w.uid = "root"
	c.fail(twstat, wstatMsg(1, w))
	w = keep()
	w.mode = dmdir | 0755
	c.fail(twstat, wstatMsg(1, w))
	w = keep()
	w.name = "../escaped"
	c.fail(twstat, wstatMsg(1, w))
	if _, err := os.Stat(filepath.Join(dir, "escaped")); err == nil {
		t.Error("renamed out of the directory")
	}
}

func TestAttachFollowsTheLink(t *testing.T) {
	a, b := tree(t, "which=a"), tree(t, "which=b")
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	fs := New(link)
	t.Cleanup(func() { fs.Close() })

	which := func() string {
		c := dial(t, fs)
		c.attach()
		c.walk(0, 1, "which")
		c.open(1, oread)
		return string(c.readAll(1))
	}
	if got := which(); got != "a" {
		t.Fatalf("first attach serves %q", got)
	}
	os.Remove(link)
	if err := os.Symlink(b, link); err != nil {
		t.Fatal(err)
	}
	if got := which(); got != "b" {
		t.Errorf("attach after the swap serves %q", got)
	}
}

func TestAttachToMissingDirectoryFails(t *testing.T) {
	c := dial(t, New(filepath.Join(t.TempDir(), "nope")))
	c.version(8192, "9P2000")
	c.fail(tattach, enc{}.u32(0).u32(nofid).s("glenda").s(""))
}

func TestCreateTakesThePermissionsOfTheDirectory(t *testing.T) {
	dir := tree(t, "d/")
	os.Chmod(filepath.Join(dir, "d"), 0750)
	c := serve(t, dir)
	c.walk(0, 1, "d")
	c.create(1, "f", 0666, owrite)
	c.walk(0, 2, "d")
	c.create(2, "sub", dmdir|0777, oread)
	for name, want := range map[string]os.FileMode{"f": 0640, "sub": 0750} {
		if fi, err := os.Stat(filepath.Join(dir, "d", name)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want mode %v", name, fi, err, want)
		}
	}
}

// 9front's compilers create their output with DMTMP, a hint to backups
// that a file server without backups ignores.
func TestCreateWithDMTMP(t *testing.T) {
	dir := tree(t)
	os.Chmod(dir, 0775)
	c := serve(t, dir)
	c.walk(0, 1)
	c.create(1, "smoke.j", 0x04000000|0664, owrite)
	if fi, err := os.Stat(filepath.Join(dir, "smoke.j")); err != nil || fi.Mode() != 0664 {
		t.Errorf("created %v, %v", fi, err)
	}
	// Append-only and exclusive-use files are not supported.
	for _, perm := range []uint32{0x40000000, 0x20000000} {
		c.walk(0, 2)
		c.fail(tcreate, enc{}.u32(2).s("x").u32(perm|0664).u8(owrite))
		c.clunk(2)
	}
}
