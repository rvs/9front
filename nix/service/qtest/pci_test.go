package qtest

import (
	"testing"

	"bvflab/internal/qemu"
)

// No PCIe host in the DT: no PCI devices.
func TestNoPCI(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.DeleteRange(`pci@30000000 \{`, `^\t\t\};`)
	}})
	c.RC()
	c.Lacks(`ls '#$/pci'`, "ctl")
}

// BARs that overflow the 32-bit window panic before any is assigned.
func TestPCIBarWin(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Args: virtioNet, DTS: func(d *DTS) {
		d.Sub(`(0x2000000 0x00 0x40000000 0x00 0x40000000 0x00) 0x40000000`, `${1} 0x1000`)
	}})
	c.Want("panic: pci: BARs need ")
	c.Want("window has 0x1000")
}

// virtio-net on PCIe gets a BAR; its interrupts through the PLIC carry
// DHCP.
func TestPCINet(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{SMP: 2, Args: virtioNet})
	c.RC()
	c.Has(`cat '#$/pci/'*ctl`, "1:40000000")
	dhcp(c)
}

// A PCIe host whose reg gives no ECAM is refused, not guessed at.
func TestPCINoECAM(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Replace(`reg = <0x00 0x30000000 0x00 0x10000000>`, `reg = <0x00 0x30000000 0x00 0x00>`)
	}})
	c.Want("panic: pci: 0x30000000: ecam size 0x0")
}

// A 32-bit window the CPU sees elsewhere is reported: no PCI devices.
func TestPCINoWin(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Replace(`0x2000000 0x00 0x40000000 0x00 0x40000000`, `0x2000000 0x00 0x40000000 0x00 0x50000000`)
	}})
	c.Want("pci: 0x30000000: no usable 32-bit memory window")
	c.RC()
	c.Lacks(`ls '#$/pci'`, "ctl")
}
