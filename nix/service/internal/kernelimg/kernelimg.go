// Package kernelimg pulls one kernel out of a CI artifact.
//
// Artifacts are attacker-controlled input (any PR can change what the
// build packs), so nothing is ever unpacked to disk: the zip is read in
// place, the tarball inside it is streamed under byte and entry limits,
// and only the one named regular file is returned, in memory.
package kernelimg

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

// ErrNoKernel means the artifact is well formed but lacks the kernel,
// e.g. because the commit predates the board's kernel configuration.
var ErrNoKernel = errors.New("kernel not in artifact")

// Limits bound the work done on an artifact.
type Limits struct {
	MaxZip     int64 // size of the downloaded zip
	MaxTarball int64 // decompressed bytes read from the tarball
	MaxKernel  int64 // size of the kernel
	MaxEntries int   // tar entries scanned
}

// Extract returns the regular file member from the gzipped tarball
// named tarball inside the zip at zipPath.
func Extract(zipPath, tarball, member string, lim Limits) ([]byte, error) {
	var out []byte
	err := withMember(zipPath, tarball, lim, func(rc io.Reader) error {
		gz, err := gzip.NewReader(rc)
		if err != nil {
			return fmt.Errorf("%s: %w", tarball, err)
		}
		lr := &limitedReader{r: gz, n: lim.MaxTarball}
		out, err = scanTar(tar.NewReader(lr), lr, member, lim)
		return err
	})
	return out, err
}

// Tarball copies the gzipped tarball named tarball inside the zip at
// zipPath to w, as it is.
func Tarball(zipPath, tarball string, w io.Writer, lim Limits) error {
	return withMember(zipPath, tarball, lim, func(rc io.Reader) error {
		n, err := io.Copy(w, io.LimitReader(rc, lim.MaxZip+1))
		if err == nil && n > lim.MaxZip {
			err = fmt.Errorf("%s is over %d bytes", tarball, lim.MaxZip)
		}
		return err
	})
}

// withMember calls f with the contents of the zip's member tarball.
func withMember(zipPath, tarball string, lim Limits, f func(io.Reader) error) error {
	zf, err := os.Open(zipPath)
	if err != nil {
		return err
	}
	defer zf.Close()
	st, err := zf.Stat()
	if err != nil {
		return err
	}
	if st.Size() > lim.MaxZip {
		return fmt.Errorf("artifact zip is %d bytes, limit %d", st.Size(), lim.MaxZip)
	}
	zr, err := zip.NewReader(zf, st.Size())
	if err != nil {
		return fmt.Errorf("artifact zip: %w", err)
	}
	var m *zip.File
	for _, e := range zr.File {
		if path.Clean(e.Name) != tarball {
			continue
		}
		if m != nil {
			return fmt.Errorf("artifact zip has %s twice", tarball)
		}
		m = e
	}
	if m == nil {
		return fmt.Errorf("%w: no %s in artifact", ErrNoKernel, tarball)
	}
	rc, err := m.Open()
	if err != nil {
		return fmt.Errorf("%s: %w", tarball, err)
	}
	defer rc.Close()
	return f(rc)
}

func scanTar(tr *tar.Reader, lr *limitedReader, member string, lim Limits) ([]byte, error) {
	var found []byte
	for n := 0; ; n++ {
		if n >= lim.MaxEntries {
			return nil, fmt.Errorf("tarball has more than %d entries", lim.MaxEntries)
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if lr.over {
				return nil, fmt.Errorf("tarball decompresses past %d bytes", lim.MaxTarball)
			}
			return nil, fmt.Errorf("tarball: %w", err)
		}
		if path.Clean(h.Name) != member {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("tarball has %s twice", member)
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s is not a regular file (type %q)", member, h.Typeflag)
		}
		if h.Size > lim.MaxKernel {
			return nil, fmt.Errorf("%s is %d bytes, limit %d", member, h.Size, lim.MaxKernel)
		}
		found = make([]byte, h.Size)
		if _, err := io.ReadFull(tr, found); err != nil {
			return nil, fmt.Errorf("%s: %w", member, err)
		}
	}
	if lr.over {
		return nil, fmt.Errorf("tarball decompresses past %d bytes", lim.MaxTarball)
	}
	if found == nil {
		return nil, fmt.Errorf("%w: no %s in tarball", ErrNoKernel, member)
	}
	return found, nil
}

// limitedReader fails, rather than reporting EOF, once n bytes are read,
// so that a decompression bomb cannot pass for a short archive.
type limitedReader struct {
	r    io.Reader
	n    int64
	over bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		l.over = true
		return 0, errors.New("decompression limit reached")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// Validate checks for the RISC-V boot image header that U-Boot's booti
// requires (Linux Documentation/riscv/boot-image-header.rst): 64 bytes
// with magic2 "RSC\x05" at offset 0x38.
func Validate(k []byte) error {
	if len(k) < 64 {
		return fmt.Errorf("kernel is %d bytes, shorter than a RISC-V image header", len(k))
	}
	if !bytes.Equal(k[0x38:0x3c], []byte("RSC\x05")) {
		return fmt.Errorf("no RISC-V image header (magic2 %q)", k[0x38:0x3c])
	}
	return nil
}
