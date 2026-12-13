package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"bvflab/internal/qemutest"
)

// runQemu is the CI's launcher, .github/ci/qemu, of the checkout that
// holds the current directory: `nixy qemu [-riscv64 ...]` runs it with
// the flags, and ROOT, KERNEL, MEM, SMP, SERIAL and SERVICE override
// its defaults.  It replaces nixy, so exits with QEMU's status.
func runQemu(args []string) error {
	top, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := qemutest.Checkout(top, ".github/ci/qemu")
	if err != nil {
		return err
	}
	launcher := filepath.Join(repo, ".github/ci/qemu")
	return fmt.Errorf("qemu: %w", syscall.Exec(launcher, append([]string{launcher}, args...), os.Environ()))
}
