package agent

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Serve carries out one command from the controller, as the forced
// command of its ssh key:
//
//	submit id	kernel on stdin; prints ok
//	submit id sha	a tar of kernel and userland.tar.gz on stdin; prints ok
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
	case verb == "submit" && len(f) == 3:
		want = 3
	}
	if len(f) != want {
		return fmt.Errorf("refused: %.80q", cmdline)
	}
	switch verb {
	case "submit":
		var sub Submission
		var err error
		if len(f) == 3 {
			sub, err = readSubmission(stdin)
			sub.SHA = f[2]
		} else {
			sub.Kernel, err = io.ReadAll(io.LimitReader(stdin, MaxKernel+1))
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
