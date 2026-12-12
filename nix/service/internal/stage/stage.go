// Package stage puts a job's files on the board's boot partition.
//
// The board runs Linux between jobs.  Its staging account accepts one
// key whose forced command allows only "stage" (a tar of kernel and
// ci.scr on stdin), "clear" and "check"; a root helper on the board
// writes the files, ci.scr last.
package stage

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"bvflab/internal/sshcmd"
)

type SSH struct {
	Host       string // user@host
	Key        string // identity file
	KnownHosts string
	Command    string        // default "ssh"
	Timeout    time.Duration // per attempt
	Retries    int           // attempts when ssh cannot connect
	RetryDelay time.Duration
}

// order in the tar: ci.scr last, so it never names a missing kernel
var names = []string{"kernel", "ci.scr"}

func (s *SSH) Stage(files map[string][]byte) error {
	if len(files) != len(names) {
		return fmt.Errorf("stage: want exactly %v", names)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range names {
		b, ok := files[n]
		if !ok {
			return fmt.Errorf("stage: want exactly %v", names)
		}
		h := &tar.Header{Name: n, Mode: 0644, Size: int64(len(b)), Typeflag: tar.TypeReg, ModTime: time.Now()}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(b); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return s.run(context.Background(), "stage", buf.Bytes(), "staged")
}

func (s *SSH) Clear() error { return s.run(context.Background(), "clear", nil, "") }

// Check succeeds when the board is up in Linux and ready to stage.
func (s *SSH) Check(ctx context.Context) error { return s.run(ctx, "check", nil, "ok") }

func (s *SSH) run(ctx context.Context, verb string, stdin []byte, want string) error {
	c := sshcmd.Client{Host: s.Host, Key: s.Key, KnownHosts: s.KnownHosts, Command: s.Command,
		Timeout: s.Timeout, Retries: s.Retries, RetryDelay: s.RetryDelay}
	out, err := c.RunRetry(ctx, stdin, verb)
	if err != nil {
		return fmt.Errorf("board %w", err)
	}
	if msg := strings.TrimSpace(string(out)); want != "" && !strings.Contains(msg, want) {
		return fmt.Errorf("board %s: unexpected reply %q", verb, msg)
	}
	return nil
}
