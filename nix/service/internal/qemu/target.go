package qemu

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"nixy/internal/boot"
	"nixy/internal/console"
)

// A Target is QEMU as a boot.Machine: each job's kernel is booted as a
// Boot boots it, on a root that is the target's or the job's, and the
// machine is the process, so there is nothing to stage and nothing to
// bring back to rest.
type Target struct {
	// Boot is the machine.  A job without a kernel boots its Kernel,
	// or the root's for the architecture if it has none.  The job's
	// files are made in its Dir.
	Boot Boot
	// Root is what the kernel mounts as its root: a directory, used as
	// it is, so that what the system writes stays; or the tarball of
	// one, which each job unpacks anew.  A job's own Userland, a
	// tarball, replaces it.
	Root string
	Dir  string // where each job's files go; the system's temporary directory if empty

	// What the console must show for the kernel to pass or to fail; a
	// job's replace them.  The default is the shell's prompt, a terminal's
	// or a cpu server's, and a panic.
	Pass, Fail []*regexp.Regexp
	Timeout    time.Duration // start to verdict; three minutes if zero
	Linger     time.Duration // reading after the verdict; one second if zero
}

var (
	defaultPass = []*regexp.Regexp{regexp.MustCompile(`^\S*[%#] $`)}
	defaultFail = []*regexp.Regexp{regexp.MustCompile(`panic: `)}
)

// Prepare makes the job's files, the kernel and the root, and the process
// that will boot them.
func (t *Target) Prepare(ctx context.Context, job boot.Job) (*boot.Boot, error) {
	dir, err := os.MkdirTemp(t.Dir, "nixy-qemu-")
	if err != nil {
		return nil, err
	}
	p, err := t.process(ctx, dir, job)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	rules := console.Rules{Nonce: job.Nonce, Pass: boot.Markers(job.Pass, t.Pass, defaultPass), Fail: boot.Markers(job.Fail, t.Fail, defaultFail)}
	timeout, linger := t.Timeout, t.Linger
	if job.Timeout != 0 {
		timeout = job.Timeout
	}
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	if linger == 0 {
		linger = time.Second
	}
	return &boot.Boot{
		Console: p,
		Input:   p,
		Start:   func(context.Context) error { return p.Start() },
		Stop: func(context.Context) (bool, string, error) {
			// qemu that stopped by itself with an error never
			// ran the job.
			if exited, err := p.Exited(); exited && err != nil {
				p.Close()
				return true, "", fmt.Errorf("qemu: %w: %s", err, p.Stderr())
			}
			p.Close()
			return true, "", nil
		},
		Close:   func() { p.Close(); os.RemoveAll(dir) },
		Timeout: timeout,
		Linger:  linger,
		Judge:   console.NewDirect(rules),
	}, nil
}

// process makes the files of the job in dir, and the process.
func (t *Target) process(ctx context.Context, dir string, job boot.Job) (*Proc, error) {
	b := t.Boot
	b.Dir, b.Log = dir, nil
	if job.BootArgs != "" {
		b.Args = job.BootArgs
	}
	var err error
	if job.NetRoot != "" {
		b.NetRoot, b.RootSpec = GuestAddr(job.NetRoot), job.RootSpec
	} else if b.Root, err = t.root(ctx, dir, job); err != nil {
		return nil, err
	}
	switch {
	case len(job.Kernel) == 0 && b.Kernel == "" && b.Root == "":
		return nil, fmt.Errorf("qemu: a root on the network, and no kernel to boot on it")
	case len(job.Kernel) == 0 && b.Kernel == "":
		k, err := Kernel(b.Arch, b.CPUWait)
		if err != nil {
			return nil, err
		}
		b.Kernel = filepath.Join(b.Root, k)
	case len(job.Kernel) == 0:
	default:
		b.Kernel = filepath.Join(dir, "kernel")
		if b.Arch == "arm64" {
			b.Kernel += ".u"
		}
		if err := os.WriteFile(b.Kernel, job.Kernel, 0o644); err != nil {
			return nil, err
		}
	}
	argv, err := b.Cmdline(ctx)
	if err != nil {
		return nil, err
	}
	return NewProc(ctx, argv)
}

// GuestAddr is how the guest reaches addr: the user network's gateway
// is the host's loopback.
func GuestAddr(addr string) string {
	if ip := net.ParseIP(addr); ip != nil && ip.IsLoopback() {
		return "10.0.2.2"
	}
	return addr
}

// root returns the directory that the job's kernel mounts.
func (t *Target) root(ctx context.Context, dir string, job boot.Job) (string, error) {
	if len(job.Userland) > 0 {
		return unpack(ctx, dir, bytes.NewReader(job.Userland), "")
	}
	fi, err := os.Stat(t.Root)
	switch {
	case t.Root == "":
		return "", fmt.Errorf("qemu: the target has no root, and the job has no userland: set root")
	case err != nil:
		return "", err
	case fi.IsDir():
		return t.Root, nil
	}
	return unpack(ctx, dir, nil, t.Root)
}

// unpack unpacks a gzipped tarball, from r or from the file, into a
// directory of dir.
func unpack(ctx context.Context, dir string, r *bytes.Reader, file string) (string, error) {
	root := filepath.Join(dir, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		return "", err
	}
	args := []string{"-x", "-z", "-f", "-", "-C", root}
	if r == nil {
		args[3] = file
	}
	cmd := exec.CommandContext(ctx, "tar", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	if r != nil {
		cmd.Stdin = r
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("qemu: unpack the root: tar: %w: %s", err, bytes.TrimSpace(out))
	}
	return root, nil
}

// Recover reports whether the qemu of the target is there to run.
func (t *Target) Recover(context.Context) (bool, string) {
	bin := t.Boot.Binary
	if bin == "" {
		var err error
		if bin, err = Binary(t.Boot.Arch); err != nil {
			return false, err.Error()
		}
	}
	if _, err := exec.LookPath(bin); err != nil {
		return false, err.Error()
	}
	return true, ""
}
