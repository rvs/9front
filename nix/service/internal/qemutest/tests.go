package qemutest

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Tests are the kernel's tests, from the CI's .github/ci/qemutest/*.t:
// the ones at the top for 9rva23, the others for the kernel each
// names.
var Tests = []*Test{
	{
		Name:  "aia",
		Doc:   "virt with an APLIC and IMSICs instead of the PLIC; DHCP through MSIs",
		Board: "virt,aia=aplic-imsic",
		SMP:   2,
		QEMU:  Net,
		Script: func(c *C) {
			c.Want("aplic: 96 sources")
			c.RC()
			dhcp(c)
		},
	},
	{
		Name:  "aiasense",
		Doc:   "APLIC source modes come from the DT's interrupt flags",
		Board: "virt,aia=aplic-imsic",
		DTS: Within("serial@10000000 {", "};",
			Replace("interrupts = <0x0a 0x04>;", "interrupts = <0x0a 0x01>;")),
		Script: func(c *C) {
			c.Want("aplic: src 10 for eia32: cfg 4 ")
		},
	},
	{
		Name: "aibox",
		Doc: "the AIBOX-K3 shares the CoM260 compatible and is told apart by the " +
			"root model.  The module then drives K3 hardware, so stop at the choice.",
		DTS: Edits(
			Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k3-com260", "spacemit,k3", "riscv-virtio";`),
			Replace(`model = "riscv-virtio,qemu";`, `model = "Firefly AIBOX-K3";`)),
		Script: func(c *C) {
			c.WantNot("soc: k3-com260-ifx", "soc: aibox-k3")
		},
	},
	{
		Name: "bankorder",
		Doc:  "the bank holding the kernel is not the first /memory node: 2 GiB of RAM, used once",
		Mem:  "2G",
		DTS: Edits(
			Before("\tmemory@80000000 {", memory("c0000000", "0x00 0xc0000000 0x00 0x40000000")),
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000>;")),
		Script: func(c *C) {
			c.Want("meminit: bank 0x80800000-")
			c.RC()
			c.Has(swap("memory", 2000000000, 2147483648), "memory ok")
		},
	},
	{
		Name:   "banks2",
		Doc:    "two adjacent /memory nodes make one bank; with half of RAM for the kernel, user pages come from the second node",
		Mem:    "2G",
		Append: "console=0 *kernelpercent=50",
		DTS: Edits(
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000>;"),
			InRoot(memory("c0000000", "0x00 0xc0000000 0x00 0x40000000"))),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x100000000")
			c.Want("meminit: bank 0x80800000-")
			c.RC()
			c.Has(swap("memory", 2000000000, 2147483648), "memory ok")
			c.Has(bigstring, "16777216 1048576")
		},
	},
	{
		Name: "com260",
		Doc:  "the CoM260 IFX compatibles prefix the AIBOX module's too, but its model is not an AIBOX",
		DTS: Edits(
			Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k3-com260-ifx", "spacemit,k3-com260", "spacemit,k3", "riscv-virtio";`),
			Replace(`model = "riscv-virtio,qemu";`, `model = "SpacemiT K3 CoM260 IFX";`)),
		Script: func(c *C) {
			c.WantNot("soc: aibox-k3", "soc: k3-com260-ifx")
		},
	},
	{
		Name: "cputype",
		Doc:  "/dev/cputype names the port and says how idle harts wait",
		SMP:  2,
		Script: func(c *C) {
			c.RC()
			c.Has("cat /dev/cputype", "riscv64 ", "idle wfi, sending IPIs")
		},
	},
	{
		Name: "dmarange",
		Doc: "DMA reaches only the 1:1 dma-ranges window holding the kernel, so " +
			"the kernel's memory stays below its end; offset windows, windows " +
			"elsewhere such as K1's for its RCPU, buses with other cell sizes " +
			"and disabled buses do not count",
		Mem: "2G",
		DTS: InRoot(`	dmabus {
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
	};
`),
		Script: func(c *C) {
			c.Want("meminit: dma limit 0x90000000")
			c.RC()
			c.Has(`awk 'NF == 2 && $2 == "kernel" { if($1 > 50000 && $1 <= 65536) print "kernel ok"; else print "kernel " $1 }' /dev/swap`, "kernel ok")
			c.Has(swap("memory", 2000000000, 2147483648), "memory ok")
		},
	},
	{
		Name: "dupbank",
		Doc:  "/memory nodes overlapping the kernel's bank, listed before it: every page is in one bank only",
		Mem:  "2G",
		DTS: Before("\tmemory@80000000 {",
			memory("c0000000", "0x00 0xc0000000 0x00 0x40000000")+
				memory("a0000000", "0x00 0xa0000000 0x00 0x10000000")),
		Script: func(c *C) {
			c.Want("meminit: bank 0x80800000-")
			c.RC()
			c.Has(swap("memory", 2000000000, 2147483648), "memory ok")
		},
	},
	{
		Name: "e820",
		Doc: "*e820 replaces the device tree's RAM: 0xb0000000-0xc0000000 is in " +
			"the tree but not used, 0xc0000000-0xd0000000 is used but not in the " +
			"tree.  Its type 2 region and the tree's reserved memory are holes.",
		Mem:    "2G",
		Append: "console=0 *e820='1 0x80000000 0xb0000000 2 0xa0000000 0xa1000000 1 0xc0000000 0xd0000000'",
		DTS: Edits(
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000>;"),
			InRoot(`	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		fixed@98000000 {
			reg = <0x00 0x98000000 0x00 0x1000000>;
		};
	};
`)),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x100000000")
			c.Want("meminit: bank 0x80800000-0x98000000")
			c.Want("meminit: bank 0x99000000-0xa0000000")
			c.Want("meminit: bank 0xa1000000-0xb0000000")
			c.Want("meminit: bank 0xc0000000-0xd0000000")
			c.RC()
			c.Has(swap("memory", 1031000000, 1031798784), "memory ok")
		},
	},
	{
		Name: "fakenodes",
		Doc:  "K1/K3 nodes that are disabled, or on the wrong SoC, attach nothing",
		DTS: Overlay(`/ {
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
};
`),
		Script: func(c *C) {
			c.RC()
			c.Has(`cat '#P/archctl'`, "soc virt riscv-virtio")
			c.Lacks(`ls '#S'`, "sdM", "sdN")
			c.Lacks(`ls '#J'`, "i2c")
			c.Lacks(`ls '#u'`, "ep")
		},
	},
	{
		Name: "forkwake",
		Doc: "a process readied for an idle hart wakes it: four copies of a fork " +
			"loop, each wired to its own hart, take about twice as long as one, " +
			"not a hundred times, each fork waiting for clock ticks",
		SMP: 4,
		Script: func(c *C) {
			c.RC()
			ForkWake(c, 4)
		},
	},
	{
		Name: "handoff",
		Doc: "SBI cold-boots hart 2, which hands the boot to hart 0; all harts " +
			"come up.  OpenSBI 1.7 honours cold-boot-harts, QEMU 8.2's doesn't.",
		SMP:  4,
		QEMU: []string{"-bios", "/usr/lib/riscv64-linux-gnu/opensbi/generic/fw_dynamic.bin"},
		DTS: Edits(
			ReplaceRe(`^\t\tcpu@2 \{`, "\t\tcpu2: cpu@2 {"),
			Overlay(`/ {
	chosen {
		opensbi-config {
			compatible = "opensbi,config";
			cold-boot-harts = <&cpu2>;
		};
	};
};
`)),
		Script: func(c *C) {
			c.Want("Boot HART ID")
			c.WantNot("\n", ": 2\r")
			c.Want("hartid 0 dtb")
			c.RC()
			c.Has("cat /dev/sysstat", "          0 ", "          3 ")
		},
	},
	{
		Name:   "highbank",
		Doc:    "a bank above the first 6 GiB, with a hole below it: uzero moves up, and user pages come from that bank",
		Mem:    "5G",
		Append: "console=0 *kernelpercent=50",
		DTS: Edits(
			Replace("reg = <0x00 0x80000000 0x01 0x40000000>;", "reg = <0x00 0x80000000 0x00 0x40000000>;"),
			InRoot(memory("180000000", "0x01 0x80000000 0x00 0x40000000"))),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x1c0000000")
			c.Want("meminit: bank 0x180000000-")
			c.RC()
			c.Has(bigstring, "16777216 1048576")
		},
	},
	{
		Name: "k1",
		Doc: "a root compatible naming the K1 selects its SoC module.  The module " +
			"then drives K1 hardware that virt lacks, so stop at the choice.",
		DTS: Replace(`compatible = "riscv-virtio";`, `compatible = "spacemit,k1-x", "riscv-virtio";`),
		Script: func(c *C) {
			c.WantNot("soc: virt", "soc: k1")
		},
	},
	{
		Name: "longline",
		Doc:  "a 400-byte line typed at the console arrives whole",
		Script: func(c *C) {
			c.RC()
			c.Has(Longline, "len 400")
		},
	},
	{
		Name: "lowmem",
		Doc: "the kernel sits 256MiB into RAM; RAM below it is used too, less the " +
			"firmware's own reserved-memory nodes.  The kernel's share covers " +
			"only part of it, so user pages and DMA buffers come from there.",
		LoadAddr: 0x90200000,
		Append:   "console=0 *kernelpercent=10",
		QEMU:     Net,
		Script: func(c *C) {
			c.WantNot("bank 0x80000000-", "-0x90000000")
			c.Want("meminit: bank 0x90800000-")
			c.RC()
			c.Has(swap("memory", 1060000000, 1073741824), "memory ok")
			c.Has(bigstring, "16777216 1048576")
			dhcp(c)
		},
	},
	{
		Name: "memrsv",
		Doc:  "the device tree header's /memreserve/ entries are left out of RAM, rounded to whole pages",
		DTS:  After("/dts-v1/;", "/memreserve/ 0x90000000 0x1000000;\n/memreserve/ 0xa0000800 0x1000;\n"),
		Script: func(c *C) {
			c.Want("meminit: bank 0x80800000-0x90000000")
			c.Want("meminit: bank 0x91000000-0xa0000000")
			c.Want("meminit: bank 0xa0002000-")
			c.RC()
		},
	},
	{
		Name: "memsplit",
		Doc:  "one /memory node with two <base size> pairs, as U-Boot writes them: 2 GiB of RAM, used once",
		Mem:  "2G",
		DTS:  Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000 0x00 0xc0000000 0x00 0x40000000>;"),
		Script: func(c *C) {
			c.Want("meminit: bank 0x80800000-")
			c.RC()
			c.Has(swap("memory", 2000000000, 2147483648), "memory ok")
		},
	},
	{
		Name: "nointc",
		Doc:  "no interrupt controller in the DT: no guessed address, said so",
		DTS:  Delete("plic@c000000 {", "\t\t};"),
		Script: func(c *C) {
			c.WantNot("plic:", "intrinit: no interrupt controller")
		},
	},
	{
		Name: "nomap",
		Doc: "a pool that must not be mapped is left out, like the BeagleV-Fire's " +
			"uncached aliases of RAM; disabled nodes don't count.  QEMU before " +
			"10.0 puts the DTB, which the kernel reserves, below 3GiB, splitting " +
			"the first bank, so its start and end are matched separately.",
		Mem: "2G",
		DTS: Edits(
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000>;"),
			InRoot(memory("c0000000", "0x00 0xc0000000 0x00 0x40000000")+`	memory@200000000 {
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
	};
`)),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x100000000")
			c.Want("meminit: bank 0x80800000")
			c.Want("-0xe0000000")
			c.Want("meminit: bank 0xf0000000-")
			c.RC()
			c.Has(swap("memory", 1800000000, 1879048192), "memory ok")
		},
	},
	{
		Name: "nopci",
		Doc:  "no PCIe host in the DT: no PCI devices",
		DTS:  Delete("pci@30000000 {", "\t\t};"),
		Script: func(c *C) {
			c.RC()
			c.Lacks(`ls '#$/pci'`, "ctl")
		},
	},
	{
		Name: "pcibarwin",
		Doc:  "BARs that overflow the 32-bit window panic before any is assigned",
		QEMU: Net,
		DTS: Replace("0x2000000 0x00 0x40000000 0x00 0x40000000 0x00 0x40000000",
			"0x2000000 0x00 0x40000000 0x00 0x40000000 0x00 0x1000"),
		Script: func(c *C) {
			c.Want("panic: pci: BARs need ")
			c.Want("window has 0x1000")
		},
	},
	{
		Name: "pcinet",
		Doc:  "virtio-net on PCIe gets a BAR; its interrupts through the PLIC carry DHCP",
		SMP:  2,
		QEMU: Net,
		Script: func(c *C) {
			c.RC()
			c.Has(`cat '#$/pci/'*ctl`, "1:40000000")
			dhcp(c)
		},
	},
	{
		Name: "pcinoecam",
		Doc:  "a PCIe host whose reg gives no ECAM is refused, not guessed at",
		DTS:  Replace("reg = <0x00 0x30000000 0x00 0x10000000>", "reg = <0x00 0x30000000 0x00 0x00>"),
		Script: func(c *C) {
			c.Want("panic: pci: 0x30000000: ecam size 0x0")
		},
	},
	{
		Name: "pcinowin",
		Doc:  "a 32-bit window the CPU sees elsewhere is reported: no PCI devices",
		DTS:  Replace("0x2000000 0x00 0x40000000 0x00 0x40000000", "0x2000000 0x00 0x40000000 0x00 0x50000000"),
		Script: func(c *C) {
			c.Want("pci: 0x30000000: no usable 32-bit memory window")
			c.RC()
			c.Lacks(`ls '#$/pci'`, "ctl")
		},
	},
	{
		Name: "plicnosctx",
		Doc:  "a PLIC with M-mode contexts only is refused, not guessed at",
		SMP:  2,
		DTS:  Lines("interrupts-extended", ReplaceRe(` 0x[0-9a-f]* 0x09`, "")),
		Script: func(c *C) {
			c.Want("panic: plic: no S-mode context for hart 0")
		},
	},
	{
		Name: "regs",
		Doc:  "the kernel keeps a process's sstatus: SPP written into its /proc/n/regs would make sret return to supervisor mode",
		Script: func(c *C) {
			c.RC()
			Regs(c)
		},
	},
	{
		Name: "resv",
		Doc: "regions at a fixed place in /reserved-memory are left out of every " +
			"bank, the kernel's included; reusable pools are RAM, even one over " +
			"the kernel as on K1.  QEMU before 10.0 puts the DTB, which the " +
			"kernel reserves, below 3GiB, splitting the second bank, so its start " +
			"and end are matched separately.",
		Mem: "2G",
		DTS: Edits(
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x40000000>;"),
			InRoot(memory("c0000000", "0x00 0xc0000000 0x00 0x40000000")+`	reserved-memory {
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
	};
`)),
		Script: func(c *C) {
			c.Want("meminit: bank 0x80800000-0xa0000000")
			c.Want("meminit: bank 0xa1000000")
			c.Want("-0xd0000000")
			c.Want("meminit: bank 0xe0000000-")
			c.RC()
			c.Has(swap("memory", 1800000000, 1853882368), "memory ok")
		},
	},
	{
		Name: "smallbank",
		Doc: "the kernel's bank holds 64 MiB, the rest of RAM is elsewhere, " +
			"so user pages and much of the kernel heap come from the second bank",
		Mem:  "2G",
		QEMU: Net,
		DTS: Edits(
			Replace(ram2G, "reg = <0x00 0x80000000 0x00 0x4000000>;"),
			InRoot(memory("c0000000", "0x00 0xc0000000 0x00 0x40000000"))),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x100000000")
			c.Want("meminit: bank 0xc0000000-")
			c.RC()
			c.Has(bigstring, "16777216 1048576")
			dhcp(c)
		},
	},
	{
		Name: "smp",
		Doc:  "all harts of a 4-way virt come up",
		SMP:  4,
		Script: func(c *C) {
			c.RC()
			c.Has("cat /dev/sysstat", "          0 ", "          3 ")
		},
	},
	{
		Name: "uzero1g",
		Doc:  "1 GiB of RAM: user space starts at the 4 GiB floor",
		Script: func(c *C) {
			c.Want("meminit: uzero 0x100000000")
			c.RC()
			c.Has("cat /proc/$pid/segment", "Text", "100000000")
		},
	},
	{
		Name: "uzero5g",
		Doc:  "5 GiB of RAM from 2 GiB: user space starts at 7 GiB, above it",
		Mem:  "5G",
		SMP:  2,
		Script: func(c *C) {
			c.Want("meminit: uzero 0x1c0000000")
			c.RC()
			c.Has("cat /proc/$pid/segment", "Text", "1c0000000")
		},
	},
	{
		Name:   "uzeroset",
		Doc:    "*uzero moves user space to 64 GiB",
		Append: "console=0 *uzero=0x1000000000",
		Script: func(c *C) {
			c.Want("meminit: uzero 0x1000000000")
			c.RC()
			c.Has("cat /proc/$pid/segment", "Text", "1000000000")
		},
	},
	{
		Name: "virt",
		Doc:  "QEMU virt boots to a shell; virt is a SoC module; PLIC from the DT",
		Script: func(c *C) {
			c.Want("plic: 95 sources, context 1")
			c.RC()
			c.Has(`cat '#P/archctl'`, "soc virt riscv-virtio")
		},
	},
	{
		Name:   "rva20/smoke",
		Kernel: "9rva20",
		Doc: "9rva20 on two harts without Sstc, Svpbmt, Zicbom or Zicboz: " +
			"both come up and the timer, set through SBI, ticks",
		CPU: "rv64,sstc=false,svpbmt=false,zicbom=false,zicboz=false",
		SMP: 2,
		Script: func(c *C) {
			c.Want("l2init: no Zicbom; fences only, not DMA-safe")
			c.RC()
			c.Has("cat /dev/sysstat", "          0 ", "          1 ")
			c.Has("sleep 2; echo slept", "slept")
		},
	}, {
		Name:   "maxion/smoke",
		Kernel: "9maxion",
		Doc: "9maxion on a hart without Svpbmt, Zicbom or Sstc, as the Maxion's, " +
			"with no packet page or time sample in the device tree",
		CPU:    MaxionCPU,
		Append: maxionAppend,
		Script: func(c *C) {
			c.Want("maxion: Sv48 active")
			c.Want("rtc: no host time sample")
			c.RC()
			c.Has(`cat '#r/rtcctl'`, "cold reset")
			c.Lacks(`ls '#E'`, "mxpctl")
		},
	},
	{
		Name:   "maxion/mxp",
		Kernel: "9maxion",
		Doc: "9maxion with the host's packet mailbox bootstrap and time sample in the device tree, " +
			"loaded at 0x100200000 in 5GiB of RAM: the RAM below the kernel is used too, and the tree, " +
			"which QEMU puts below 3GiB, is mapped apart.  The page is in QEMU's PCIe ECAM, which reads " +
			"no firmware, so the link stops at the attach check, which is awaited before typing; " +
			"ipconfig still binds it with the netdev medium.",
		Mem:      "5G",
		LoadAddr: 0x100200000,
		CPU:      MaxionCPU,
		Append:   maxionAppend,
		DTS: Edits(
			After("\tchosen {", "\t\tesperanto,mxpacket-page-initialized;\n"+
				"\t\tesperanto,mxpacket-abi = <1>;\n"+
				"\t\tesperanto,mxpacket-fw-id = <1 2 3 4>;\n"+
				"\t\tainekko,rtc-sample = <0 0 0x17979cfe 0x362a0000>;\n"),
			InRoot("packet@30001000 {\n"+
				"\t\tcompatible = \"esperanto,maxion-packet-v1\";\n"+
				"\t\treg = <0 0x30001000 0 0x1000>;\n"+
				"\t};\n")),
		Script: func(c *C) {
			c.Want("maxion: Sv48 active, satp 0x9000000000")
			c.Want("maxion: kernel 0x100000000..")
			c.Want("maxion: RAM 0x8")
			c.Want("..0x1c0000000")
			c.Want("rtc: host sample 1700000000.000000000")
			// The stop message comes before or after the prompt,
			// but not into a command.
			if !strings.Contains(c.Want("bootargs is"), "mxp: link stopped") {
				c.Want("mxp: link stopped: attach: fault firmware")
			}
			c.Send("!rc\r")
			c.Want("% ")
			c.Has(DTBMagic, "d0 0d fe ed")
			c.Run(`bind -a '#I' /net`)
			c.Lacks(`ip/ipconfig -m 1500 netdev '#E/mxp' 192.0.2.2 255.255.255.255 192.0.2.1 >[2=1]`, "bind netdev")
			c.Has(`cat '#E/mxpctl'`, "stopped attach")
		},
	},
	{
		Name:   "maxion/card",
		Kernel: "9maxion",
		Doc: "the card's layout: 9maxion at 0x8600200000 in sparse RAM, of which the tree gives it " +
			"only the GiB at 0x8600000000, as the host's does.  That RAM is out of Sv39's reach " +
			"and user space starts at 1TiB.",
		Board:    "virt,memory-backend=m",
		Mem:      "544G",
		QEMU:     []string{"-object", "memory-backend-ram,id=m,size=544G,reserve=off"},
		LoadAddr: 0x8600200000,
		CPU:      MaxionCPU,
		Append:   maxionAppend,
		DTS: Edits(
			Replace("memory@80000000 {", "memory@8600000000 {"),
			Replace("reg = <0x00 0x80000000 0x88 0x00>;", "reg = <0x86 0x00 0x00 0x40000000>;")),
		Script: func(c *C) {
			c.Want("meminit: uzero 0x10000000000")
			c.Want("maxion: Sv48 active")
			c.Want("maxion: kernel 0x8600000000..")
			c.Want("..0x8640000000")
			c.Want("M memory: ")
			c.Want("rtc: no host time sample")
			c.RC()
			c.Has(DTBMagic, "d0 0d fe ed")
			c.Has(`cat '#r/rtcctl'`, "cold reset")
		},
	},
	{
		Name:   "maxion/smp",
		Kernel: "9maxion",
		Doc: "9maxion on four harts: all come up, and user processes run on all of them, " +
			"not only on cpu0",
		CPU:    MaxionCPU,
		SMP:    4,
		Append: maxionSMPAppend,
		Script: func(c *C) {
			c.Want("maxion: Sv48 active")
			c.Want("cpu3: hart 3 online")
			c.RC()
			Busy(c, 4)
		},
	},
	{
		Name:   "maxion/fpswitch",
		Kernel: "9maxion",
		Doc: "9maxion on four harts: processes that the scheduler switches between, and moves " +
			"between harts, keep their own floating point registers: eight awk sums at once must all be exact",
		CPU:    MaxionCPU,
		SMP:    4,
		Append: maxionSMPAppend,
		Script: func(c *C) {
			c.RC()
			FPSwitch(c)
		},
	},
	{
		Name:   "maxion/banks",
		Kernel: "9maxion",
		Doc:    "9maxion maps every RAM bank, around a reserved hole, and runs programs in all of them",
		CPU:    MaxionCPU,
		Mem:    "8G",
		Append: maxionAppend,
		DTS: Overlay(`/ {
	memory@80000000 { reg = <0x0 0x80000000 0x0 0x80000000>; };
	memory@100000000 { device_type = "memory"; reg = <0x1 0x0 0x1 0x80000000>; };
	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		hole@140100000 { reg = <0x1 0x40100000 0x0 0x200000>; no-map; };
	};
};
`),
		Script: func(c *C) {
			c.Want("maxion: Sv48 active")
			c.Want("maxion: kernel 0x80000000..")
			c.Want("..0x140100000")
			c.Want("maxion: RAM 0x140300000..0x280000000")
			c.RC()
			c.Has(`awk -F/ '/ user$/ { print ($2 > 1000000? "many": "few") }' /dev/swap`, "many")
			c.SetTimeout(900 * time.Second)
			c.Run(`fn dbl { awk 'BEGIN { s = t = "0123456789abcdef"; while(length(s) < 2^28) s = s s; while(length(t) < 2^28) t = t t; print length(s), (s == t? "same": "differ") }' }`)
			c.Has(`{for(i in 1 2 3) {dbl &}; wait} | awk '{ t++ } $0 == "268435456 same" { n++ } END { print "copies", n+0, "same of", t+0 }'`, "copies 3 same of 3")
		},
	},
	{
		Name:   "maxion/cpuwait",
		Kernel: "9maxioncpuwait",
		Doc: "9maxioncpuwait as a cpu server: factotum takes the keys from the boot file system's " +
			"/lib/nvram without asking on the console.  With no interface to configure, the cpuwait " +
			"method fails and bootrc prompts again.",
		CPU:    MaxionCPU,
		Append: "console=0 *soc=maxion *ncpu=1 *uartpoll=1 service=cpu nobootprompt=cpuwait",
		Script: func(c *C) {
			c.WantNot("authid", "bootargs is")
			c.Send("!rc\r")
			c.Want("% ")
			c.Has("cat /dev/hostowner", "glenda")
			c.Has("echo $nvram", "/lib/nvram")
			c.Has("mount /srv/factotum /mnt && cat /mnt/factotum/ctl", "dom=front", "user=glenda")
		},
	},
}

// ram2G is virt's one /memory node with 2 GiB of RAM.
const ram2G = "reg = <0x00 0x80000000 0x00 0x80000000>;"

// memory is a /memory node in the root.
func memory(at, reg string) string {
	return "\tmemory@" + at + " {\n\t\tdevice_type = \"memory\";\n\t\treg = <" + reg + ">;\n\t};\n"
}

// swap prints "what ok" if /dev/swap's count of what is in (lo, hi].
func swap(what string, lo, hi int64) string {
	return `awk '$2 == "` + what + `" { if($1 > ` + strconv.FormatInt(lo, 10) + ` && $1 <= ` + strconv.FormatInt(hi, 10) +
		`) print "` + what + ` ok"; else print "` + what + ` " $1 }' /dev/swap`
}

// bigstring builds a 16 MiB string in awk: user memory works.
const bigstring = `awk 'BEGIN { s = "0123456789abcdef"; for(i = 0; i < 20; i++) s = s s; print length(s), gsub(/0123456789abcdef/, "", s) }'`

// dhcp configures the first ethernet with DHCP from QEMU.
func dhcp(c *C) {
	c.Run(`bind -a '#I' /net; bind -a '#l0' /net`)
	c.Run("ip/ipconfig ether /net/ether0")
	c.Has("cat /net/ndb", "ip=10.0.2.15")
}

// Longline types a 400-byte line and prints its length: the console
// takes it whole.
var Longline = "echo " + func() string {
	var b strings.Builder
	for i := range 100 {
		fmt.Fprintf(&b, "a%03d", i)
	}
	return b.String()
}() + ` | awk '{ print "len", length($0) }'`

// DTBMagic prints the first bytes of the device tree the kernel got.
const DTBMagic = `xd -b '#P/dtb' | sed 1q`

// The Maxion's harts lack Svpbmt, Zicbom and Sstc.
const MaxionCPU = "rv64,svpbmt=false,zicbom=false,sstc=false"

const (
	maxionAppend    = "console=0 user=glenda *soc=maxion *ncpu=1 *uartpoll=1"
	maxionSMPAppend = "console=0 user=glenda *soc=maxion *uartpoll=1"
)

// Busy runs eight processes making system calls and checks that the
// n harts all did some.  The braces around sys & matter: without them
// rc runs the whole loop in one background process.  Reading
// /dev/random first waits out the randomseed kproc, which keeps one
// hart busy until the generator is seeded.
func Busy(c *C, n int) {
	c.Run(`dd -if /dev/random -of /dev/null -bs 8 -count 1 >[2]/dev/null`)
	c.Run(`fn sys { dd -if /dev/zero -of /dev/null -bs 1 -count 20000 >[2]/dev/null }`)
	c.Has(`{for(i in 1 2 3 4 5 6 7 8) {sys &}; wait} ; awk '$4 > 20000 { n++ } END { print "busy", n+0, "of", NR }' /dev/sysstat`,
		fmt.Sprintf("busy %d of %d", n, n))
}

// ForkWake forks 20 times wired to hart 0, then n copies of that at
// once, each wired to its own hart, three times, and wants the copies
// to take less than ten times as long as one.  Reading /dev/random
// first waits out the randomseed kproc: while it runs, idle harts spin
// instead of sleeping and miss no wakeups.
func ForkWake(c *C, n int) {
	var h []string
	for i := range n {
		h = append(h, fmt.Sprint(i))
	}
	c.Run(`dd -if /dev/random -of /dev/null -bs 8 -count 1 >[2]/dev/null`)
	c.Run(`fn fk { for(i in 1 2 3 4) for(j in 1 2 3 4 5) @{ x=$i } }`)
	c.Run(`fn on { rfork e; bh=$1 bf=$2 rc -c 'echo wired $bh >/proc/$pid/ctl; $bf' }`)
	c.Run(`fn all { for(h in ` + strings.Join(h, " ") + `) { on $h fk & }; wait }`)
	c.Run("fn t { x=`{cat /dev/time}; echo $x(2) }")
	c.Run("fn w { echo `{t; on 0 fk; t; all; t} }")
	c.Has(`{w; w; w} | awk '{ r = ($3-$2)/($2-$1); print "ratio", r; if(r > m) m = r } END { if(m < 10) print "forks scale" }'`, "forks scale")
}

// Regs writes a byte with SPP set over the second byte of a sleeping
// process's sstatus in its /proc/n/regs, then waits for the process:
// if the kernel took the byte, the sleep would return to supervisor
// mode at a user address.
func Regs(c *C) {
	c.Has(`sleep 3 & sleep 1; awk 'BEGIN { printf "%c", 1 }' | dd -of /proc/$apid/regs -bs 1 -oseek 257 -count 1 -trunc 0 >[2=1]; wait; echo sleep done`,
		"1+0 records out", "sleep done")
}

// FPSwitch runs eight floating point sums at once; all must be exact.
func FPSwitch(c *C) {
	c.Run(`fn fsum { awk 'BEGIN { for(i = 1; i <= 200000; i++) s += sqrt(i); printf "%.3f\n", s }' }`)
	c.Has(`{for(i in 1 2 3 4 5 6 7 8) {fsum &}; wait} | awk '$1 == "59628702.799" { n++ } END { print "fp", n+0, "of", NR }'`, "fp 8 of 8")
}
