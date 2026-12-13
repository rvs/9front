package qtest

import (
	"testing"

	"bvflab/internal/qemu"
)

// QEMU virt boots to a shell; the first free 2MiB of RAM, after the
// kernel, is uncached; virt is a SoC module; PLIC from the DT; the cpu
// line names the machine by its model.
func TestVirt(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{})
	c.Want("meminit: uncached 0x80800000-0x80a00000")
	c.Want("plic: 95 sources, context 1")
	c.Want("MHz riscv-virtio,qemu")
	c.RC()
	c.Has(`cat '#P/archctl'`, "soc virt riscv-virtio")
}

// A root compatible naming the K1 selects its SoC module.  The module
// then drives K1 hardware that virt lacks, so stop at the choice.
func TestK1(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k1-x", "riscv-virtio";`)
	}})
	c.WantNot("soc: virt", "soc: k1")
}

// The AIBOX-K3 shares the CoM260 compatible and is told apart by the
// root model.  The module then drives K3 hardware, so stop at the
// choice.
func TestAIBox(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k3-com260", "spacemit,k3", "riscv-virtio";`)
		d.Replace(`model = "riscv-virtio,qemu";`, `model = "Firefly AIBOX-K3";`)
	}})
	c.WantNot("soc: k3-com260-ifx", "soc: aibox-k3")
}

// The CoM260 IFX compatibles prefix the AIBOX module's too, but its
// model is not an AIBOX.
func TestCoM260(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k3-com260-ifx", "spacemit,k3-com260", "spacemit,k3", "riscv-virtio";`)
		d.Replace(`model = "riscv-virtio,qemu";`, `model = "SpacemiT K3 CoM260 IFX";`)
	}})
	c.WantNot("soc: aibox-k3", "soc: k3-com260-ifx")
}

// K1/K3 nodes that are disabled, or on the wrong SoC, attach nothing.
func TestFakeNodes(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Append(`/ {
	fake {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		compatible = "simple-bus";
		ranges;
		mmc@d4281000 { compatible = "spacemit,k1-sdhci"; reg = <0x0 0xd4281000 0x0 0x200>; status = "disabled"; };
		usb@c0a00000 { compatible = "spacemit,k1-dwc3"; reg = <0x0 0xc0a00000 0x0 0x10000>; status = "disabled"; };
		usb@81400000 { compatible = "spacemit,k3-dwc3"; reg = <0x0 0x81400000 0x0 0x10000>; phy-names = "usb2-phy", "usb3-phy"; status = "disabled"; };
		i2c@d4010800 { compatible = "spacemit,k1-i2c"; reg = <0x0 0xd4010800 0x0 0x38>; };
	};
};`)
	}})
	c.RC()
	c.Has(`cat '#P/archctl'`, "soc virt riscv-virtio")
	c.Lacks(`ls '#S'`, "sdM", "sdN")
	c.Lacks(`ls '#J'`, "i2c")
	c.Lacks(`ls '#u'`, "ep")
}

// With no root model, cpuidprint names the machine by its first root
// compatible.
func TestNoModel(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Delete(`model = "riscv-virtio,qemu";`)
	}})
	c.Want("MHz riscv-virtio")
}

// With neither a root model nor a compatible, cpuidprint says so.
func TestNoName(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.Delete(`model = "riscv-virtio,qemu";`)
		d.Delete(`compatible = "riscv-virtio";`)
	}})
	c.Want("MHz RISC-V (dtb has no model - FIX IT!)")
}
