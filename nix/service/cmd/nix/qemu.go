package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"

	"bvflab/internal/qemu"
)

// runQemu is the CI's launcher, .github/ci/qemu, run at the top of a
// checkout with binaries in it: `nix qemu [-riscv64 ...]`.  ROOT,
// KERNEL, MEM, SMP, SERIAL and SERVICE override the defaults.  It
// exits with QEMU's status.
func runQemu(args []string) error {
	top, err := os.Getwd()
	if err != nil {
		return err
	}
	host := qemu.Host{OS: runtime.GOOS, Arch: runtime.GOARCH}
	m, err := qemu.Launch(qemu.Input{Args: args, Env: os.Getenv, Top: top, Host: host})
	if err != nil {
		if err.Error() == qemu.Usage {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return err
	}
	work, err := os.MkdirTemp("", "bvf-lab-qemu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	p, err := m.Plan(host, qemu.QMPProbe, work)
	if err != nil {
		return err
	}
	if err := p.Prepare(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "nix: qemu: "+p.Notice)

	// The terminal's signals go to QEMU, which decides; it is killed
	// only if it outlives a second one.
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := p.Command(ctx)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		n := 0
		for s := range sigs {
			if n++; n > 1 {
				cancel()
			}
			cmd.Process.Signal(s)
		}
	}()
	err = cmd.Wait()
	if p.Kitty {
		os.Stdout.WriteString(qemu.KittyRestore)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		os.RemoveAll(work)
		code := ee.ExitCode()
		if code < 0 {
			code = 1
		}
		os.Exit(code)
	}
	return err
}
