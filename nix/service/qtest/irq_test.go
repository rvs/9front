package qtest

import (
	"testing"

	"bvflab/internal/qemu"
)

// aplicimsic is virt with an APLIC and IMSICs instead of the PLIC.
const aplicimsic = "virt,aia=aplic-imsic"

// virt with an APLIC and IMSICs instead of the PLIC; DHCP through MSIs.
func TestAIA(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Board: aplicimsic, SMP: 2, Args: virtioNet})
	c.Want("aplic: 96 sources")
	c.RC()
	dhcp(c)
}

// APLIC source modes come from the DT's interrupt flags.
func TestAIASense(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Board: aplicimsic, DTS: func(d *DTS) {
		d.SubIn(`serial@10000000 \{`, `\};`, `interrupts = <0x0a 0x04>;`, `interrupts = <0x0a 0x01>;`)
	}})
	c.Want("aplic: src 10 for eia32: cfg 4 ")
}

// No interrupt controller in the DT: no guessed address, said so.
func TestNoINTC(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.DeleteRange(`plic@c000000 \{`, `^\t\t\};`)
	}})
	c.WantNot("plic:", "intrinit: no interrupt controller")
}

// A PLIC with M-mode contexts only is refused, not guessed at.
func TestPLICNoSCtx(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{SMP: 2, DTS: func(d *DTS) {
		d.SubOn(`interrupts-extended`, ` 0x[0-9a-f]* 0x09`, "")
	}})
	c.Want("panic: plic: no S-mode context for hart 0")
}
