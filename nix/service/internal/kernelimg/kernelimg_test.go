package kernelimg

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var lim = Limits{MaxZip: 1 << 20, MaxTarball: 1 << 20, MaxKernel: 64 << 10, MaxEntries: 100}

type ent struct {
	name string
	typ  byte
	body []byte
	size int64 // header size if body is nil
}

func tgz(t *testing.T, ents ...ent) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range ents {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0755, Size: int64(len(e.body))}
		if typ == tar.TypeSymlink || typ == tar.TypeLink {
			h.Linkname = "elsewhere"
			h.Size = 0
		}
		if typ == tar.TypeDir {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			tw.Write(e.body)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipFile(t *testing.T, files map[string][]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.zip")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for n, b := range files {
		w, _ := zw.Create(n)
		w.Write(b)
	}
	zw.Close()
	f.Close()
	return p
}

func kernel(n int) []byte {
	k := make([]byte, n)
	copy(k[0x38:], "RSC\x05")
	k[0] = 0x6f
	return k
}

func TestExtractFindsMember(t *testing.T) {
	k := kernel(5000)
	z := zipFile(t, map[string][]byte{"riscv64.tar.gz": tgz(t,
		ent{name: "riscv64/", typ: tar.TypeDir},
		ent{name: "riscv64/bin/ls", body: []byte("ls")},
		ent{name: "riscv64/9bvf", body: k},
		ent{name: "riscv64/9rva23", body: kernel(100)},
	)})
	got, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", lim)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, k) {
		t.Fatal("wrong bytes")
	}
}

func TestExtractNormalisesDotSlash(t *testing.T) {
	z := zipFile(t, map[string][]byte{"riscv64.tar.gz": tgz(t, ent{name: "./riscv64/9bvf", body: kernel(100)})})
	if _, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", lim); err != nil {
		t.Fatal(err)
	}
}

func TestExtractMissing(t *testing.T) {
	z := zipFile(t, map[string][]byte{"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9rva23", body: kernel(100)})})
	if _, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", lim); !errors.Is(err, ErrNoKernel) {
		t.Fatalf("err = %v, want ErrNoKernel", err)
	}
	z = zipFile(t, map[string][]byte{"other.tar.gz": tgz(t, ent{name: "riscv64/9bvf", body: kernel(100)})})
	if _, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", lim); !errors.Is(err, ErrNoKernel) {
		t.Fatalf("missing tarball: err = %v, want ErrNoKernel", err)
	}
}

func TestExtractRejectsHostileArchives(t *testing.T) {
	big := kernel(int(lim.MaxKernel) + 1)
	bomb := bytes.Repeat([]byte{0}, int(lim.MaxTarball)+1)
	many := []ent{}
	for i := 0; i < lim.MaxEntries+1; i++ {
		many = append(many, ent{name: "riscv64/f" + strings.Repeat("x", i%50), body: []byte("x")})
	}
	cases := map[string]map[string][]byte{
		"symlink":       {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", typ: tar.TypeSymlink})},
		"hardlink":      {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", typ: tar.TypeLink})},
		"directory":     {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", typ: tar.TypeDir})},
		"oversized":     {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", body: big})},
		"gzip bomb":     {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/zeros", body: bomb}, ent{name: "riscv64/9bvf", body: kernel(100)})},
		"too many":      {"riscv64.tar.gz": tgz(t, append(many, ent{name: "riscv64/9bvf", body: kernel(100)})...)},
		"duplicate":     {"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", body: kernel(100)}, ent{name: "riscv64/9bvf", body: kernel(200)})},
		"not gzip":      {"riscv64.tar.gz": []byte("plain text, not gzip")},
		"truncated tar": {"riscv64.tar.gz": truncGz(t)},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			z := zipFile(t, files)
			k, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", lim)
			if err == nil {
				t.Fatalf("accepted; got %d bytes", len(k))
			}
			if errors.Is(err, ErrNoKernel) && name != "too many" {
				t.Errorf("hostile archive reported as merely missing: %v", err)
			}
		})
	}
}

func truncGz(t *testing.T) []byte {
	b := tgz(t, ent{name: "riscv64/9bvf", body: bytes.Repeat([]byte("k"), 3000)})
	return b[:len(b)/2]
}

func TestExtractRejectsBigZip(t *testing.T) {
	z := zipFile(t, map[string][]byte{"riscv64.tar.gz": tgz(t, ent{name: "riscv64/9bvf", body: kernel(100)})})
	small := lim
	small.MaxZip = 10
	if _, err := Extract(z, "riscv64.tar.gz", "riscv64/9bvf", small); err == nil {
		t.Fatal("accepted zip over MaxZip")
	}
}

func TestExtractRejectsNonZip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.zip")
	os.WriteFile(p, []byte("<html>not a zip</html>"), 0644)
	if _, err := Extract(p, "riscv64.tar.gz", "riscv64/9bvf", lim); err == nil {
		t.Fatal("accepted non-zip")
	}
}

func TestValidate(t *testing.T) {
	real, err := os.ReadFile("testdata/9bvf10.head")
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(real); err != nil {
		t.Errorf("real 9bvf kernel header: %v", err)
	}
	if err := Validate(kernel(64)); err != nil {
		t.Errorf("minimal header: %v", err)
	}
	bad := kernel(4096)
	copy(bad[0x38:], "ARM\x64")
	for name, k := range map[string][]byte{"short": kernel(64)[:63], "magic": bad, "empty": nil} {
		if Validate(k) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTarballCopiesTheCompressedMember(t *testing.T) {
	tg := tgz(t, ent{name: "riscv64/9bvf", body: kernel(100)}, ent{name: "riscv64/bin/rc", body: []byte("rc")})
	z := zipFile(t, map[string][]byte{"riscv64.tar.gz": tg, "other": []byte("x")})
	var buf bytes.Buffer
	if err := Tarball(z, "riscv64.tar.gz", &buf, lim); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), tg) {
		t.Fatal("wrong bytes")
	}
	if err := Tarball(z, "amd64.tar.gz", &buf, lim); !errors.Is(err, ErrNoKernel) {
		t.Fatalf("err = %v", err)
	}
	small := lim
	small.MaxZip = 10
	if err := Tarball(z, "riscv64.tar.gz", &buf, small); err == nil {
		t.Fatal("no size limit")
	}
}
