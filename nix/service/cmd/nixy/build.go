package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"nixy/internal/expect"
	"nixy/internal/qemu"
)

// tries is how many times build boots the guest.
const tries = 2

// runBuild rebuilds an architecture's userland and kernels in an amd64
// guest and packs them as ARCH.tar.gz.  It runs at the top of a fresh
// checkout, which it makes a root with the amd64 binaries of
// AMD64.tar.gz, and boots that root as a cpu server that runs
// buildarch.  A guest that prints nothing for the idle time, panics or
// stops is tried once more from a clean checkout, after git reset
// --hard and git clean -ffdx; a build that fails is not.
func runBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	dir := fs.String("C", ".", "build in the checkout `dir`")
	idle := fs.Duration("idle", 10*time.Minute, "how long the guest may print nothing")
	smp := fs.Int("smp", runtime.NumCPU(), "the guest's `CPUs`, one mk job each")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: nixy build [-C dir] [-idle d] [-smp n] arch amd64.tar.gz\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 2 {
		fs.Usage()
		os.Exit(2)
	}
	seed, err := filepath.Abs(fs.Arg(1))
	if err != nil {
		return err
	}
	if err := os.Chdir(*dir); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return buildArch(ctx, fs.Arg(0), seed, *idle, *smp)
}

func buildArch(ctx context.Context, arch, seed string, idle time.Duration, smp int) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	// git clean would remove a seed in the checkout.
	if r, err := filepath.Rel(dir, seed); err == nil && filepath.IsLocal(r) {
		return fmt.Errorf("%s is in the checkout", seed)
	}
	if _, err := os.Stat(filepath.Join(dir, arch, "mkfile")); err != nil {
		return fmt.Errorf("no architecture %s: %v", arch, err)
	}
	for try := 1; ; try++ {
		if try > 1 {
			if err := clean(ctx); err != nil {
				return err
			}
		}
		if err := setup(ctx, arch, seed); err != nil {
			return err
		}
		retry, err := build(ctx, dir, idle, smp)
		if err == nil {
			break
		}
		if !retry || try == tries || ctx.Err() != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "\nnixy: build: %v; trying again\n", err)
	}
	return pack(ctx, arch)
}

// setup makes the checkout a root: binaries and the empty directories
// git cannot track, from the amd64 tarball, a time zone, and a network
// database whose entry for the guest's NIC makes cpurc configure it.
// Booted as a cpu server, the guest runs buildarch from cpurc's last
// hook, /cfg/$sysname/cpustart; the ndb entry names it 9.
func setup(ctx context.Context, arch, seed string) error {
	if err := command(ctx, "tar", "-xf", seed); err != nil {
		return err
	}
	if err := copyDir("sys/lib/dist/ndb", "lib/ndb"); err != nil {
		return err
	}
	if err := appendFile("lib/ndb/local", "sys=9 dom=front ether=525400123456\n"); err != nil {
		return err
	}
	if err := copyFile("adm/timezone/US_Pacific", "adm/timezone/local"); err != nil {
		return err
	}
	if err := os.MkdirAll("cfg/9", 0777); err != nil {
		return err
	}
	cpustart := "/usr/glenda/bin/rc/buildarch " + arch + " && echo BATCH-PASS || echo BATCH-FAIL\n"
	return os.WriteFile("cfg/9/cpustart", []byte(cpustart), 0666)
}

// build boots the root in dir with smp CPUs and waits for buildarch.
func build(ctx context.Context, dir string, idle time.Duration, smp int) (retry bool, err error) {
	// The nvram goes outside the root, which is packed.
	tmp, err := os.MkdirTemp("", "nixy-build-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	b := qemu.Boot{
		Arch:    "amd64",
		Kernel:  filepath.Join(dir, "amd64/9pc64"),
		Root:    dir,
		Service: "cpu",
		SMP:     smp,
		Dir:     tmp,
		Name:    "build",
		Log:     os.Stdout,
	}
	vm, err := b.Start(ctx)
	if err != nil {
		return false, err
	}
	defer vm.Close()
	vm.Timeout = idle
	retry, err = wait(vm.Session)
	if errors.Is(err, errStopped) {
		if s := vm.Stderr(); s != "" {
			err = fmt.Errorf("%v; qemu: %s", err, s)
		}
	}
	return retry, err
}

// errStopped is wait's error when the console closes: qemu exited.
var errStopped = errors.New("the guest stopped")

// wait reads the console a line at a time until buildarch says how it
// went.  Each line must come within s.Timeout.
func wait(s *expect.Session) (retry bool, err error) {
	var last string
	for {
		line, err := s.Want("\n")
		var e *expect.Error
		switch {
		case errors.As(err, &e) && e.Reason == "timeout":
			return true, fmt.Errorf("the guest printed nothing for %v after %q", s.Timeout, last)
		case errors.As(err, &e) && e.Reason == "eof":
			return true, fmt.Errorf("%w after %q", errStopped, last)
		case errors.As(err, &e):
			return true, fmt.Errorf("the guest printed %q", e.Text)
		case err != nil:
			return true, err
		case strings.Contains(line, "BATCH-PASS"):
			return false, nil
		case strings.Contains(line, "BATCH-FAIL"):
			return false, errors.New("the build failed")
		}
		if l := strings.TrimSpace(line); l != "" {
			last = l
		}
	}
}

// pack writes ARCH.tar.gz.  include and mkfile are tracked sources,
// not products.  rootstub's directories go in without their contents,
// so that unpacking the tarball over a checkout makes a root.
func pack(ctx context.Context, arch string) error {
	stub, err := os.ReadFile("sys/lib/rootstub")
	if err != nil {
		return err
	}
	args := []string{"-czf", arch + ".tar.gz", "--exclude=" + arch + "/include", "--exclude=" + arch + "/mkfile",
		arch, "acme/bin/" + arch, "lib/ndb", "adm/timezone/local", "--no-recursion"}
	for _, l := range strings.Split(string(stub), "\n") {
		if d, ok := strings.CutPrefix(l, "mkdir -p "); ok {
			args = append(args, strings.Fields(d)...)
		}
	}
	return command(ctx, "tar", args...)
}

// clean makes the checkout what git checked out.
func clean(ctx context.Context) error {
	if err := command(ctx, "git", "reset", "-q", "--hard"); err != nil {
		return err
	}
	return command(ctx, "git", "clean", "-q", "-ffdx")
}

func command(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %v", name, err)
	}
	return nil
}

// copyDir is cp -R src/. dst: files that dst has are overwritten and
// keep their modes.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, r), 0777)
		}
		return copyFile(p, filepath.Join(dst, r))
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func appendFile(name, s string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(s); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
