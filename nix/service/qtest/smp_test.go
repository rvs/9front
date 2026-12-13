package qtest

import (
	"testing"

	"bvflab/internal/qemu"
	"bvflab/internal/qemutest"
)

// /dev/cputype names the port and says how idle harts wait.
func TestCPUType(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{SMP: 2})
	c.RC()
	c.Has(`cat /dev/cputype`, "riscv64 ", "idle wfi, sending IPIs")
}

// All harts of a 4-way virt come up; /dev/cputype, formatted on
// whichever hart runs init0, has the clock cpu0 measured.
func TestSMP(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{SMP: 4})
	c.RC()
	harts(c, 4)
	c.Lacks(`cat '#P/cputype'`, "riscv64 0")
}

// A process readied for an idle hart wakes it: four copies of a fork
// loop, each wired to its own hart, take about twice as long as one,
// not a hundred times, each fork waiting for clock ticks.
func TestForkWake(t *testing.T) {
	c := bootalone(t, rva23, qemu.Machine{SMP: 4})
	c.RC()
	qemutest.ForkWake(c.C, 4)
}

// opensbi is the firmware of TestHandoff.
const opensbi = "/usr/lib/riscv64-linux-gnu/opensbi/generic/fw_dynamic.bin"

// SBI cold-boots hart 2, which hands the boot to hart 0; all harts come
// up.  OpenSBI 1.7 honours cold-boot-harts, QEMU 8.2's doesn't.
func TestHandoff(t *testing.T) {
	needfile(t, opensbi)
	c := boot(t, rva23, qemu.Machine{SMP: 4, Bios: opensbi, DTS: func(d *DTS) {
		d.Sub(`^\t\tcpu@2 \{`, "\t\tcpu2: cpu@2 {")
		d.Append(`/ {
	chosen {
		opensbi-config {
			compatible = "opensbi,config";
			cold-boot-harts = <&cpu2>;
		};
	};
};`)
	}})
	c.Want("Boot HART ID")
	c.WantNot("\n", ": 2\r")
	c.Want("hartid 0 dtb")
	c.RC()
	harts(c, 4)
}

// The kernel keeps a process's sstatus: SPP written into its
// /proc/n/regs would make sret return to supervisor mode.
func TestRegs(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{})
	c.RC()
	qemutest.Regs(c.C)
}

// A 400-byte line typed at the console arrives whole.
func TestLongline(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{})
	c.RC()
	c.Has(qemutest.Longline, "len 400")
}
