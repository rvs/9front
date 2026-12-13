package agent

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Serve carries out one command from the controller, as the forced
// command of its ssh key.  A submission's stdin has exactly len bytes
// with the SHA-256 sum sum, so that one cut short by a dead connection
// is refused, not run:
//
//	submit id len sum	kernel on stdin; prints ok
//	submit id userland len sum	a tar of kernel and userland.tar.gz, and maybe test.rc, on stdin; prints ok
//	status id	prints the job's Status as JSON
//	raw id		prints the job's console bytes
//	cancel id	drops the job if still queued; prints ok
//	health		prints the board's Health as JSON
func Serve(s *Spool, cmdline string, stdin io.Reader, stdout io.Writer, now time.Time) error {
	f := strings.Fields(cmdline)
	verb := ""
	if len(f) > 0 {
		verb = f[0]
	}
	want := 2
	switch {
	case verb == "health":
		want = 1
	case verb == "submit" && len(f) == 5 && f[2] == "userland":
		want = 5
	case verb == "submit":
		want = 4
	}
	if len(f) != want {
		return fmt.Errorf("refused: %.80q", cmdline)
	}
	switch verb {
	case "submit":
		var sub Submission
		userland := len(f) == 5
		in, err := newFrame(stdin, f[len(f)-2], f[len(f)-1], userland)
		if err != nil {
			return err
		}
		if userland {
			sub, err = readSubmission(in)
		} else {
			sub.Kernel, err = io.ReadAll(in)
		}
		// A cut-off stream fails the parse too; say why.
		if ferr := in.check(); ferr != nil {
			return ferr
		}
		if err != nil {
			return err
		}
		if err := s.SubmitJob(f[1], sub, now); err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, "ok")
		return err
	case "status":
		st, err := s.Status(f[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(st)
	case "raw":
		if err := checkID(f[1]); err != nil {
			return err
		}
		r, err := os.Open(s.RawPath(f[1]))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = io.Copy(stdout, r)
		return err
	case "cancel":
		if err := s.Cancel(f[1]); err != nil {
			return err
		}
		_, err := fmt.Fprintln(stdout, "ok")
		return err
	case "health":
		h, err := s.Health()
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(h)
	}
	return fmt.Errorf("refused: %.80q", cmdline)
}

// frame is the n bytes of a submission, and the sum they must have.
type frame struct {
	r    io.Reader // up to one byte more than n
	h    hash.Hash
	n    int64
	sum  []byte
	read int64
}

// newFrame reads the submission's length and sum, as the arguments of
// Serve give them.  With a userland there is room for a kernel, a
// userland and a script and the tar's own blocks; without, for a kernel.
func newFrame(r io.Reader, length, sum string, userland bool) (*frame, error) {
	n, err := strconv.ParseInt(length, 10, 64)
	max := int64(MaxKernel)
	if userland {
		max += MaxUserland + MaxScript + 1<<20
	}
	if err != nil || n < 0 || n > max {
		return nil, fmt.Errorf("submission: bad length %.40q", length)
	}
	b, err := hex.DecodeString(sum)
	if err != nil || len(b) != sha256.Size {
		return nil, fmt.Errorf("submission: bad sha-256 sum %.80q", sum)
	}
	return &frame{r: io.LimitReader(r, n+1), h: sha256.New(), n: n, sum: b}, nil
}

func (f *frame) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	f.h.Write(p[:n])
	f.read += int64(n)
	return n, err
}

// check reads what is left and fails unless there were exactly n
// bytes and they have the sum.
func (f *frame) check() error {
	io.Copy(io.Discard, f)
	switch {
	case f.read != f.n:
		return fmt.Errorf("submission: %d bytes, want %d", f.read, f.n)
	case !bytes.Equal(f.h.Sum(nil), f.sum):
		return errors.New("submission: wrong sha-256 sum")
	}
	return nil
}

// readSubmission reads a tar of exactly a kernel and a userland, and
// maybe a test script.
func readSubmission(r io.Reader) (Submission, error) {
	var sub Submission
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sub, fmt.Errorf("submission: %w", err)
		}
		var dst *[]byte
		var max int64
		switch {
		case h.Typeflag != tar.TypeReg:
		case h.Name == "kernel" && sub.Kernel == nil:
			dst, max = &sub.Kernel, MaxKernel
		case h.Name == "userland.tar.gz" && sub.Userland == nil:
			dst, max = &sub.Userland, MaxUserland
		case h.Name == "test.rc" && sub.Script == nil:
			dst, max = &sub.Script, MaxScript
		}
		if dst == nil {
			return sub, fmt.Errorf("submission: unexpected %q", h.Name)
		}
		if h.Size > max {
			return sub, fmt.Errorf("submission: %s of %d bytes is over %d", h.Name, h.Size, max)
		}
		if *dst, err = io.ReadAll(tr); err != nil {
			return sub, fmt.Errorf("submission: %w", err)
		}
	}
	if sub.Kernel == nil || sub.Userland == nil {
		return sub, errors.New("submission: want a kernel and a userland")
	}
	return sub, nil
}

// WriteSubmission writes sub's kernel, userland and script, if any, as
// readSubmission reads them.
func WriteSubmission(w io.Writer, sub Submission) error {
	tw := tar.NewWriter(w)
	for _, f := range []struct {
		name string
		b    []byte
	}{{"kernel", sub.Kernel}, {"userland.tar.gz", sub.Userland}, {"test.rc", sub.Script}} {
		if f.b == nil && f.name == "test.rc" {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0640, Size: int64(len(f.b)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tw.Write(f.b); err != nil {
			return err
		}
	}
	return tw.Close()
}
