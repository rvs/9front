package qtest

import (
	"testing"

	"bvflab/internal/qemu"
)

// The bank holding the kernel is not the first /memory node: 2 GiB of
// RAM, used once.
func TestBankOrder(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		d.InsertBefore(`^\tmemory@80000000 \{`, ram(0xc0000000, 1<<30))
		shrink(d, 2<<30, 1<<30)
	}})
	c.Want("meminit: bank 0x80a00000-")
	c.RC()
	memory(c, 2000000000, 2147483648)
}

// Two adjacent /memory nodes make one bank; with half of RAM for the
// kernel, user pages come from the second node.
func TestBanks2(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", Append: "console=0 *kernelpercent=50", DTS: func(d *DTS) {
		shrink(d, 2<<30, 1<<30)
		d.Add(ram(0xc0000000, 1<<30))
	}})
	c.Want("meminit: uzero 0x100000000")
	c.Want("meminit: bank 0x80a00000-")
	c.RC()
	memory(c, 2000000000, 2147483648)
	userpages(c)
}

// DMA reaches only the 1:1 dma-ranges window holding the kernel, so the
// kernel's memory stays below its end; offset windows, windows
// elsewhere such as K1's for its RCPU, buses with other cell sizes and
// disabled buses do not count.
func TestDMARange(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		d.Add(`	dmabus {
		compatible = "simple-bus";
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		dma-ranges = <0x00 0x00 0x00 0x00 0x00 0x90000000 0x00 0x90000000 0x01 0x00 0x00 0x10000000>;
	};
	rcpubus {
		compatible = "simple-bus";
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		dma-ranges = <0x00 0x30200000 0x00 0x300000 0x00 0xfc000>;
	};
	narrowbus {
		compatible = "simple-bus";
		#address-cells = <0x01>;
		#size-cells = <0x01>;
		dma-ranges = <0x00 0x00 0x00 0x00 0x00 0x88000000 0x00 0x00 0x00 0x00 0x00 0x00>;
	};
	offbus {
		compatible = "simple-bus";
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		dma-ranges = <0x00 0x00 0x00 0x00 0x00 0x88000000>;
		status = "disabled";
	};`)
	}})
	c.Want("meminit: dma limit 0x90000000")
	c.RC()
	c.Has(`awk 'NF == 2 && $2 == "kernel" { if($1 > 50000 && $1 <= 65536) print "kernel ok"; else print "kernel " $1 }' /dev/swap`, "kernel ok")
	memory(c, 2000000000, 2147483648)
}

// /memory nodes overlapping the kernel's bank, listed before it: every
// page is in one bank only.
func TestDupBank(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		d.InsertBefore(`^\tmemory@80000000 \{`, ram(0xc0000000, 1<<30)+"\n"+ram(0xa0000000, 1<<28))
	}})
	c.Want("meminit: bank 0x80a00000-")
	c.RC()
	memory(c, 2000000000, 2147483648)
}

// *e820 replaces the device tree's RAM: 0xb0000000-0xc0000000 is in the
// tree but not used, 0xc0000000-0xd0000000 is used but not in the tree.
// Its type 2 region and the tree's reserved memory are holes.
func TestE820(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{
		Mem:    "2G",
		Append: "console=0 *e820='1 0x80000000 0xb0000000 2 0xa0000000 0xa1000000 1 0xc0000000 0xd0000000'",
		DTS: func(d *DTS) {
			shrink(d, 2<<30, 1<<30)
			d.Add(`	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		fixed@98000000 {
			reg = <0x00 0x98000000 0x00 0x1000000>;
		};
	};`)
		}})
	c.Want("meminit: uzero 0x100000000")
	c.Want("meminit: bank 0x80a00000-0x98000000")
	c.Want("meminit: bank 0x99000000-0xa0000000")
	c.Want("meminit: bank 0xa1000000-0xb0000000")
	c.Want("meminit: bank 0xc0000000-0xd0000000")
	c.RC()
	memory(c, 1028900000, 1029701632)
}

// A bank above the first 6 GiB, with a hole below it: uzero moves up,
// and user pages come from that bank.
func TestHighBank(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "5G", Append: "console=0 *kernelpercent=50", DTS: func(d *DTS) {
		shrink(d, 5<<30, 1<<30)
		d.Add(ram(0x180000000, 1<<30))
	}})
	c.Want("meminit: uzero 0x1c0000000")
	c.Want("meminit: bank 0x180000000-")
	c.RC()
	userpages(c)
}

// The kernel sits 256MiB into RAM; RAM below it is used too, less the
// firmware's own reserved-memory nodes, and the uncached memory is its
// lowest free 2MiB.  The kernel's share covers only part of it, so user
// pages and DMA buffers come from there.
func TestLowMem(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{LoadAt: 0x90200000, Append: "console=0 *kernelpercent=10", Args: virtioNet})
	c.WantNot("bank 0x80000000-", "-0x90000000")
	c.Want("meminit: bank 0x90800000-")
	c.Want("meminit: uncached 0x80200000-0x80400000")
	c.RC()
	memory(c, 1060000000, 1073741824)
	userpages(c)
	dhcp(c)
}

// The device tree header's /memreserve/ entries are left out of RAM,
// rounded to whole pages.
func TestMemRsv(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{DTS: func(d *DTS) {
		d.MemReserve(0x90000000, 0x1000000)
		d.MemReserve(0xa0000800, 0x1000)
	}})
	c.Want("meminit: bank 0x80a00000-0x90000000")
	c.Want("meminit: bank 0x91000000-0xa0000000")
	c.Want("meminit: bank 0xa0002000-")
	c.RC()
}

// One /memory node with two <base size> pairs, as U-Boot writes them:
// 2 GiB of RAM, used once.
func TestMemSplit(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		d.Replace(reg(0x80000000, 2<<30), `reg = <0x00 0x80000000 0x00 0x40000000 0x00 0xc0000000 0x00 0x40000000>;`)
	}})
	c.Want("meminit: bank 0x80a00000-")
	c.RC()
	memory(c, 2000000000, 2147483648)
}

// A pool that must not be mapped is left out, like the BeagleV-Fire's
// uncached aliases of RAM; disabled nodes don't count.  QEMU before
// 10.0 puts the DTB, which the kernel reserves, below 3GiB, splitting
// the first bank, so its start and end are matched separately.
func TestNoMap(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		shrink(d, 2<<30, 1<<30)
		d.Add(ram(0xc0000000, 1<<30) + `
	memory@200000000 {
		device_type = "memory";
		reg = <0x02 0x00 0x00 0x40000000>;
		status = "disabled";
	};
	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		uncached {
			compatible = "shared-dma-pool";
			size = <0x00 0x10000000>;
			no-map;
			alloc-ranges = <0x00 0xe0000000 0x00 0x10000000>;
		};
		off@c0000000 {
			reg = <0x00 0xc0000000 0x00 0x10000000>;
			no-map;
			status = "disabled";
		};
	};`)
	}})
	c.Want("meminit: uzero 0x100000000")
	c.Want("meminit: bank 0x80a00000")
	c.Want("-0xe0000000")
	c.Want("meminit: bank 0xf0000000-")
	c.RC()
	memory(c, 1800000000, 1879048192)
}

// Regions at a fixed place in /reserved-memory are left out of every
// bank, the kernel's included; reusable pools are RAM, even one over
// the kernel as on K1.  QEMU before 10.0 puts the DTB, which the kernel
// reserves, below 3GiB, splitting the second bank, so its start and end
// are matched separately.
func TestResv(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", DTS: func(d *DTS) {
		shrink(d, 2<<30, 1<<30)
		d.Add(ram(0xc0000000, 1<<30) + `
	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		low@a0000000 {
			reg = <0x00 0xa0000000 0x00 0x1000000>;
			no-map;
		};
		hole@d0000000 {
			reg = <0x00 0xd0000000 0x00 0x10000000>;
			no-map;
		};
		cma {
			compatible = "shared-dma-pool";
			reusable;
			size = <0x00 0x18000000>;
			alloc-ranges = <0x00 0x80000000 0x00 0x30000000>;
		};
		pool {
			compatible = "shared-dma-pool";
			reusable;
			size = <0x00 0x1000000>;
			alloc-ranges = <0x00 0xf0000000 0x00 0x8000000>;
		};
	};`)
	}})
	c.Want("meminit: bank 0x80a00000-0xa0000000")
	c.Want("meminit: bank 0xa1000000")
	c.Want("-0xd0000000")
	c.Want("meminit: bank 0xe0000000-")
	c.RC()
	memory(c, 1800000000, 1853882368)
}

// The kernel's bank holds 64 MiB, the rest of RAM is elsewhere, so user
// pages and much of the kernel heap come from the second bank.
func TestSmallBank(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "2G", Args: virtioNet, DTS: func(d *DTS) {
		shrink(d, 2<<30, 64<<20)
		d.Add(ram(0xc0000000, 1<<30))
	}})
	c.Want("meminit: uzero 0x100000000")
	c.Want("meminit: bank 0xc0000000-")
	c.RC()
	userpages(c)
	dhcp(c)
}

// 1 GiB of RAM: user space starts at the 4 GiB floor.
func TestUzero1G(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{})
	c.Want("meminit: uzero 0x100000000")
	c.RC()
	c.Has(`cat /proc/$pid/segment`, "Text", "100000000")
}

// 5 GiB of RAM from 2 GiB: user space starts at 7 GiB, above it.
func TestUzero5G(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Mem: "5G", SMP: 2})
	c.Want("meminit: uzero 0x1c0000000")
	c.RC()
	c.Has(`cat /proc/$pid/segment`, "Text", "1c0000000")
}

// *uzero moves user space to 64 GiB.
func TestUzeroSet(t *testing.T) {
	c := boot(t, rva23, qemu.Machine{Append: "console=0 *uzero=0x1000000000"})
	c.Want("meminit: uzero 0x1000000000")
	c.RC()
	c.Has(`cat /proc/$pid/segment`, "Text", "1000000000")
}
