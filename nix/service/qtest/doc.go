// Package qtest holds the tests that boot the kernels in QEMU.  Each is
// a Go test: it describes the machine, boots a kernel on it and drives
// the console, and fails at the line that waited in vain.
//
//	go test ./qtest -root DIR [-run NAME] [-keep DIR] [-strict] [-vms N] [-qemudir DIR]
//	go test ./qtest -roots DIR -run Smoke
//
// DIR holds riscv64/9rva23, riscv64/9rva20, riscv64/9maxion and
// riscv64/9maxioncpuwait, as the CI's kernel tarball unpacks.  The
// tests need qemu-system-riscv64 (8.2 or later) and, for those that
// edit the device tree, dtc.  A test that lacks what it needs is
// skipped, or fails under -strict, which the CI uses so that a missing
// tool is not a pass.  The qemu-system-* that they run are the PATH's,
// or those in -qemudir.
//
// TestSmoke is the CI's smoke job, for 386, amd64, arm64 and riscv64.
// The DIR of -roots holds the complete roots that the CI packs,
// root-386.tar.gz and so on.  The test unpacks the root of an
// architecture, boots each of its kernels on a copy and waits for
// glenda's smoke script to say BATCH-PASS; the subtests are named by
// architecture and kernel, TestSmoke/arm64/9qemu.  It needs the network
// and the qemu-system of the architecture (x86_64 for 386 and amd64,
// aarch64, riscv64), with KVM where the host offers it.
//
// TestBootTarget and TestBootTargetFromTheConfiguration boot the kernel
// of the riscv64 root with the code of nixy boot, on a QEMU target that
// holds the root as a tarball: the first made in Go, the second found by
// name in a configuration.  They take -roots too, and without it are
// skipped, strict or not: the CI's step that runs every test but
// TestSmoke has no roots.
//
// -keep DIR leaves, for each test, what it booted: the console log, and
// the device tree and the kernel's ELF where it made them.
//
// The tests run in parallel, but only -vms machines at a time: half the
// CPUs, at most four, unless told.  On 16 CPUs that takes 103 to 113 s
// against 199 s one by one; 8 or 16 at once finish no sooner (93 s) and
// the harts of a loaded host print out of step.
//
// A test describes the machine, boots a kernel on it and drives the
// console:
//
//	func TestCPUType(t *testing.T) {
//		c := boot(t, rva23, qemu.Machine{SMP: 2})
//		c.RC()
//		c.Has("cat /dev/cputype", "riscv64 ", "idle wfi, sending IPIs")
//	}
//
// The Machine has the settings that the test changes from the default,
// and its DTS edits the machine's own device tree; an edit that
// matches nothing fails the test.  The console is expect.C, with Want,
// WantNot, Send, RC, Run, Has and Lacks.
package qtest
