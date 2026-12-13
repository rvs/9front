package qtest

import (
	"strings"
	"testing"
	"time"

	"bvflab/internal/qemu"
	"bvflab/internal/qemutest"
)

// maxionargs is the kernel command line of 9maxion on the first hart.
const maxionargs = "console=0 user=glenda *soc=maxion *ncpu=1 *uartpoll=1"

// 9maxion maps every RAM bank, around a reserved hole, and runs
// programs in all of them.
func TestMaxionBanks(t *testing.T) {
	c := boot(t, maxion, qemu.Machine{CPU: noext, Mem: "8G", Append: maxionargs, DTS: func(d *DTS) {
		d.Append(`/ {
	memory@80000000 { reg = <0x0 0x80000000 0x0 0x80000000>; };
	memory@100000000 { device_type = "memory"; reg = <0x1 0x0 0x1 0x80000000>; };
	reserved-memory {
		#address-cells = <0x02>;
		#size-cells = <0x02>;
		ranges;
		hole@140100000 { reg = <0x1 0x40100000 0x0 0x200000>; no-map; };
	};
};`)
	}})
	c.Want("maxion: Sv48 active")
	c.Want("maxion: kernel 0x80000000..")
	c.Want("..0x140100000")
	c.Want("maxion: RAM 0x140300000..0x280000000")
	c.RC()
	c.Has(`awk -F/ '/ user$/ { print ($2 > 1000000? "many": "few") }' /dev/swap`, "many")
	c.SetTimeout(900 * time.Second)
	c.Run(`fn dbl { awk 'BEGIN { s = t = "0123456789abcdef"; while(length(s) < 2^28) s = s s; while(length(t) < 2^28) t = t t; print length(s), (s == t? "same": "differ") }' }`)
	c.Has(`{for(i in 1 2 3) {dbl &}; wait} | awk '{ t++ } $0 == "268435456 same" { n++ } END { print "copies", n+0, "same of", t+0 }'`, "copies 3 same of 3")
}

// The card's layout: 9maxion at 0x8600200000 in sparse RAM, of which
// the tree gives it only the GiB at 0x8600000000, as the host's does.
// That RAM is out of Sv39's reach and user space starts at 1TiB.
func TestMaxionCard(t *testing.T) {
	c := boot(t, maxion, qemu.Machine{
		Board:  "virt,memory-backend=m",
		Mem:    "544G",
		Args:   []string{"-object", "memory-backend-ram,id=m,size=544G,reserve=off"},
		LoadAt: 0x8600200000,
		CPU:    noext,
		Append: maxionargs,
		DTS: func(d *DTS) {
			d.Replace(`memory@80000000 {`, `memory@8600000000 {`)
			d.Replace(`reg = <0x00 0x80000000 0x88 0x00>;`, `reg = <0x86 0x00 0x00 0x40000000>;`)
		}})
	c.Want("meminit: uzero 0x10000000000")
	c.Want("maxion: Sv48 active")
	c.Want("maxion: kernel 0x8600000000..")
	c.Want("..0x8640000000")
	c.Want("M memory: ")
	c.Want("rtc: no host time sample")
	c.RC()
	c.Has(qemutest.DTBMagic, "d0 0d fe ed")
	c.Has(`cat '#r/rtcctl'`, "cold reset")
}

// 9maxioncpuwait as a cpu server: factotum takes the keys from the boot
// file system's /lib/nvram without asking on the console.  With no
// interface to configure, the cpuwait method fails and bootrc prompts
// again.
func TestMaxionCPUWait(t *testing.T) {
	c := boot(t, maxioncpuwait, qemu.Machine{CPU: noext,
		Append: "console=0 *soc=maxion *ncpu=1 *uartpoll=1 service=cpu nobootprompt=cpuwait"})
	c.WantNot("authid", "bootargs is")
	c.Send("!rc\r")
	c.Want("% ")
	c.Has(`cat /dev/hostowner`, "glenda")
	c.Has(`echo $nvram`, "/lib/nvram")
	c.Has(`mount /srv/factotum /mnt && cat /mnt/factotum/ctl`, "dom=front", "user=glenda")
}

// 9maxion on four harts: processes that the scheduler switches between,
// and moves between harts, keep their own floating point registers:
// eight awk sums at once must all be exact.
func TestMaxionFPSwitch(t *testing.T) {
	c := boot(t, maxion, qemu.Machine{CPU: noext, SMP: 4, Append: "console=0 user=glenda *soc=maxion *uartpoll=1"})
	c.RC()
	qemutest.FPSwitch(c.C)
}

// 9maxion with the host's packet mailbox bootstrap and time sample in
// the device tree, loaded at 0x100200000 in 5GiB of RAM: the RAM below
// the kernel is used too, and the tree, which qemu puts below 3GiB, is
// mapped apart.  The page is in qemu's PCIe ECAM, which reads no
// firmware, so the link stops at the attach check, which is awaited
// before typing; ipconfig still binds it with the netdev medium.
func TestMaxionMXP(t *testing.T) {
	c := boot(t, maxion, qemu.Machine{Mem: "5G", LoadAt: 0x100200000, CPU: noext, Append: maxionargs, DTS: func(d *DTS) {
		d.InsertAfter(`chosen \{`, `		esperanto,mxpacket-page-initialized;
		esperanto,mxpacket-abi = <1>;
		esperanto,mxpacket-fw-id = <1 2 3 4>;
		ainekko,rtc-sample = <0 0 0x17979cfe 0x362a0000>;`)
		d.Add(`	packet@30001000 {
		compatible = "esperanto,maxion-packet-v1";
		reg = <0 0x30001000 0 0x1000>;
	};`)
	}})
	c.Want("maxion: Sv48 active, satp 0x9000000000")
	c.Want("maxion: kernel 0x100000000..")
	c.Want("maxion: RAM 0x8")
	c.Want("..0x1c0000000")
	c.Want("rtc: host sample 1700000000.000000000")
	// the stop message comes before or after the prompt, but not into a command
	if !strings.Contains(c.Want("bootargs is"), "mxp: link stopped") {
		c.Want("mxp: link stopped: attach: fault firmware")
	}
	c.Send("!rc\r")
	c.Want("% ")
	c.Has(qemutest.DTBMagic, "d0 0d fe ed")
	c.Run(`bind -a '#I' /net`)
	c.Lacks(`ip/ipconfig -m 1500 netdev '#E/mxp' 192.0.2.2 255.255.255.255 192.0.2.1 >[2=1]`, "bind netdev")
	c.Has(`cat '#E/mxpctl'`, "stopped attach")
}

// 9maxion on a hart without Svpbmt, Zicbom or Sstc, as the Maxion's,
// with no packet page or time sample in the device tree.
func TestMaxionSmoke(t *testing.T) {
	c := boot(t, maxion, qemu.Machine{CPU: noext, Append: maxionargs})
	c.Want("maxion: Sv48 active")
	c.Want("rtc: no host time sample")
	c.RC()
	c.Has(`cat '#r/rtcctl'`, "cold reset")
	c.Lacks(`ls '#E'`, "mxpctl")
}

// 9maxion on four harts: all come up, and user processes run on all of
// them, not only on cpu0.
func TestMaxionSMP(t *testing.T) {
	c := bootalone(t, maxion, qemu.Machine{CPU: noext, SMP: 4, Append: "console=0 user=glenda *soc=maxion *uartpoll=1"})
	c.Want("maxion: Sv48 active")
	c.Want("cpu3: hart 3 online")
	c.RC()
	qemutest.Busy(c.C, 4)
}
