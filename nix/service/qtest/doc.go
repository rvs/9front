// Package qtest holds the tests that boot the riscv64 kernels in QEMU.
// Each is a Go test: it describes the machine, boots a kernel on it and
// drives the console, and fails at the line that waited in vain.
//
//	go test ./qtest -root DIR [-run NAME] [-keep DIR] [-strict] [-vms N]
//	go test ./qtest -rootfs FILE -run Smoke
//
// DIR holds riscv64/9rva23, riscv64/9rva20, riscv64/9maxion and
// riscv64/9maxioncpuwait, as the CI's kernel tarball unpacks.  The
// tests need qemu-system-riscv64 (8.2 or later) and, for those that
// edit the device tree, dtc.  A test that lacks what it needs is
// skipped, or fails under -strict, which the CI uses so that a missing
// tool is not a pass.
//
// TestSmoke is the riscv64 job of .github/ci/smoke.sh.  FILE is the
// complete root that the CI packs, root-riscv64.tar.gz: the test unpacks
// it, boots 9rva23 and 9rva23cpuwait on it and waits for glenda's smoke
// script to say BATCH-PASS.  It needs the network.
//
// -keep DIR leaves, for each test, what it booted: the console log, and
// the device tree and the kernel's ELF where it made them.
//
// The tests run in parallel, but only -vms machines at a time: half the
// CPUs, at most four, unless told.  On 16 CPUs that takes 103 to 113 s
// against 199 s one by one; 8 or 16 at once finish no sooner (93 s) and
// the harts of a loaded host print out of step.
//
// A test reads like the fragment of .github/ci/qemutest that it
// replaces:
//
//	func TestCPUType(t *testing.T) {
//		c := boot(t, rva23, qemu.Machine{SMP: 2})
//		c.RC()
//		c.Has("cat /dev/cputype", "riscv64 ", "idle wfi, sending IPIs")
//	}
//
// The Machine says what the fragment's variables said; its DTS edits
// the machine's own device tree as the fragment's dts() filter did, and
// an edit that matches nothing fails the test.  The console is
// expect.C: Want, WantNot, Send, RC, Run, Has and Lacks are the Tcl
// procs of the same names.
package qtest
