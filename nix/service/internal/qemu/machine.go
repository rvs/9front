// Package qemu boots Plan 9 kernels in QEMU.  A Machine describes the
// guest; Machine.Plan turns it into a QEMU command line and the files
// that the command line names, without side effects, so that tests can
// pin both.  Launch parses the flags of the CI's .github/ci/qemu
// launcher into a Machine.
//
// The command lines and the accelerator choice come from rvs/p9cloud's
// src/boot, a Go port of the CI launcher; see NOTICE.md.
package qemu

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// Host is the machine running QEMU, in GOOS/GOARCH terms.
type Host struct{ OS, Arch string }

// Display is where the guest's screen goes.
type Display int

const (
	NoDisplay Display = iota
	VGA               // x86 VESA, in a QEMU window
	Kitty             // the Kitty terminal, over a virtio serial port
	KittyUART         // the Kitty terminal, over the x86 COM2
)

// Net is a user-mode network card.
type Net struct {
	MAC     string   // "" for QEMU's choice
	HostFwd []string // e.g. tcp:127.0.0.1:17019-:17019
}

// Machine is a guest.
type Machine struct {
	Arch   string // 386, amd64, arm64 or riscv64
	Kernel string // path of the kernel
	Mem    string // QEMU -m: 512M if empty
	SMP    string // QEMU -smp: 1 if empty; QEMU checks it
	Board  string // QEMU -M: the architecture's if empty
	CPU    string // QEMU -cpu: the architecture's if empty
	// BootArgs is the kernel command line, one plan9.ini line each.
	BootArgs []string
	// Root is a directory served to the guest over virtio 9P, mount tag
	// root, as nobootprompt=virtio9p wants; "" for none.
	Root string
	// NVRAM, when not nil, is attached read-only as a virtio disk,
	// /dev/sdF0 to an x86 guest: see package nvram.
	NVRAM []byte
	Net   *Net // nil for no network card
	// DTB, when not nil, is the device tree to boot with instead of
	// QEMU's own (arm64, riscv64).
	DTB []byte
	// LoadAddr, when not zero, is where a riscv64 kernel is loaded
	// instead of 2 MiB into RAM: the kernel goes in an ELF that says so.
	LoadAddr uint64
	// Serial is QEMU's -serial for the console: stdio if empty.
	Serial     string
	Display    Display
	KittyScale int  // HiDPI scale 0 to 8, with Kitty
	KittyEmu   bool // mouse button emulation, with Kitty
	// NoDefaults leaves out QEMU's default devices.
	NoDefaults bool
	// Extra are more QEMU arguments, last.
	Extra []string
}

// Plan is how to run QEMU.
type Plan struct {
	Qemu  string
	Args  []string
	Files map[string][]byte // to write before running, by path
	// ELF, when not nil, is the kernel to wrap in an ELF before running.
	ELF    *ELF
	Notice string // which accelerator, for people
	// Kitty is set when the guest drives the terminal, which wants
	// KittyRestore written to it after QEMU exits.
	Kitty bool
}

// ELF says where to write the kernel wrapped in an ELF.
type ELF struct {
	Kernel, Path string
	Addr         uint64
}

// Probe reports whether qemu starts a paused machine with args.
type Probe func(qemu string, args []string) bool

func x86(arch string) bool { return arch == "386" || arch == "amd64" }

// The architectures' QEMU programs, boards and CPUs.
var arches = map[string]struct{ qemu, board, cpu string }{
	"386":     {"qemu-system-x86_64", "", ""},
	"amd64":   {"qemu-system-x86_64", "", ""},
	"arm64":   {"qemu-system-aarch64", "virt,gic-version=3,highmem=off", "cortex-a72"},
	"riscv64": {"qemu-system-riscv64", "virt", "rv64,svpbmt=true,zicbom=true,sstc=true"},
}

// Plan returns how to run m on host, with generated files in dir.
// probe confirms a hardware accelerator, which is used if it works.
func (m Machine) Plan(host Host, probe Probe, dir string) (*Plan, error) {
	a, ok := arches[m.Arch]
	if !ok {
		return nil, fmt.Errorf("qemu: no architecture %q", m.Arch)
	}
	mem, smp, serial := def(m.Mem, "512M"), def(m.SMP, "1"), def(m.Serial, "stdio")
	board, cpu := def(m.Board, a.board), def(m.CPU, a.cpu)
	bootargs := append([]string(nil), m.BootArgs...)
	switch {
	case m.Display == VGA && !x86(m.Arch):
		return nil, fmt.Errorf("qemu: VGA is for x86 kernels")
	case m.Display == KittyUART && !x86(m.Arch):
		return nil, fmt.Errorf("qemu: Kitty on a UART needs an x86 COM2")
	case m.LoadAddr != 0 && m.Arch != "riscv64":
		return nil, fmt.Errorf("qemu: a load address is for riscv64 kernels")
	case m.DTB != nil && x86(m.Arch):
		return nil, fmt.Errorf("qemu: x86 has no device tree")
	case m.KittyScale < 0 || m.KittyScale > 8:
		return nil, fmt.Errorf("qemu: the Kitty scale is 0 to 8")
	}
	switch m.Display {
	case Kitty, KittyUART:
		if m.Display == KittyUART {
			bootargs = append(bootargs, "kittyuart=1", "monitor=kitty")
		} else {
			bootargs = append(bootargs, "kittyuart=virtserialport1", "monitor=kitty")
		}
		if m.KittyScale != 0 {
			bootargs = append(bootargs, fmt.Sprintf("kittyscale=%d", m.KittyScale))
		}
		if m.KittyEmu {
			bootargs = append(bootargs, "kittyemu=1")
		}
	case VGA:
		bootargs = append(bootargs, "monitor=vesa", "vgasize=1920x1080x32", "mouseport=ps2intellimouse")
	}

	p := &Plan{Qemu: a.qemu, Files: map[string][]byte{}, Kitty: m.Display == Kitty || m.Display == KittyUART}
	gfx := []string{"-display", "none"}
	if m.Display == VGA {
		gfx = []string{"-vga", "std"}
	}
	args := cat([]string{"-m", mem, "-smp", smp}, gfx,
		[]string{"-monitor", "none", "-serial", serial, "-no-reboot"})
	if m.NVRAM != nil {
		path := filepath.Join(dir, "nvram")
		p.Files[path] = m.NVRAM
		args = append(args,
			"-drive", "file="+path+",if=none,id=nvram,format=raw,readonly=on",
			"-device", "virtio-blk-pci,drive=nvram,disable-legacy=on")
	}
	switch m.Display {
	case KittyUART:
		args = append(args, "-serial", "stdio")
	case Kitty:
		// Keep the x86 COM2 backend in place for legacy UART users.
		if x86(m.Arch) {
			args = append(args, "-serial", "null")
		}
		args = append(args,
			"-chardev", "stdio,id=kitty,signal=off",
			"-device", "virtio-serial-pci,id=kittyserial,disable-legacy=on,max_ports=2",
			"-device", "virtserialport,bus=kittyserial.0,chardev=kitty,nr=1,name=org.9front.kitty")
	}

	var bios []string
	kernel := m.Kernel
	switch m.Arch {
	case "386", "amd64":
		args = append(args, "-kernel", kernel, "-append", strings.Join(bootargs, " "))
	case "arm64":
		// QEMU ignores -append for Plan 9 uImages: load a plan9.ini instead.
		size, err := membytes(mem)
		if err != nil {
			return nil, fmt.Errorf("qemu: memory must be a size such as 512M, not %s", mem)
		}
		ini := filepath.Join(dir, "plan9.ini")
		p.Files[ini] = []byte(strings.Join(bootargs, "\n") +
			fmt.Sprintf("\n*maxmem=%#x\n*ncpu=%s\n", 0x40000000+size, smp))
		args = append(args, "-kernel", strings.TrimSuffix(kernel, ".u")+".u",
			"-device", "loader,file="+ini+",addr=0x40010000,force-raw=on")
	case "riscv64":
		bios = []string{"-bios", "default"}
		if m.LoadAddr != 0 {
			p.ELF = &ELF{Kernel: kernel, Path: filepath.Join(dir, "kernel.elf"), Addr: m.LoadAddr}
			kernel = p.ELF.Path
		}
		args = append(args, "-kernel", kernel, "-append", strings.Join(bootargs, " "))
	}
	var boardArgs, cpuArgs []string
	if board != "" {
		boardArgs = []string{"-M", board}
	}
	if cpu != "" {
		cpuArgs = []string{"-cpu", cpu}
	}

	accel := "tcg"
	if hw := hwaccel(host, m.Arch); hw != "" && probe != nil {
		hwcpu := []string{"-cpu", "host"}
		// Older QEMU supports -cpu host on x86 only with KVM and HVF.
		if x86(m.Arch) && (hw == "whpx" || hw == "nvmm") {
			hwcpu = nil
		}
		if probe(p.Qemu, cat(boardArgs, hwcpu, bios, []string{"-accel", hw,
			"-m", "64M", "-smp", smp, "-S", "-nodefaults", "-display", "none",
			"-monitor", "none", "-serial", "none", "-qmp", "stdio"})) {
			accel, cpuArgs = hw, hwcpu
		}
	}
	args = cat(args, []string{"-accel", accel}, boardArgs, cpuArgs, bios)

	if m.Root != "" {
		args = append(args,
			"-fsdev", "local,id=root,path="+m.Root+",security_model=none",
			"-device", "virtio-9p-pci,fsdev=root,mount_tag=root,disable-legacy=on")
	}
	if m.Net != nil {
		dev := "virtio-net-pci,netdev=net0"
		if m.Net.MAC != "" {
			dev += ",mac=" + m.Net.MAC
		}
		netdev := "user,id=net0"
		for _, f := range m.Net.HostFwd {
			netdev += ",hostfwd=" + f
		}
		args = append(args, "-device", dev+",disable-legacy=on,romfile=", "-netdev", netdev)
	} else {
		args = append(args, "-nic", "none")
	}
	if m.DTB != nil {
		path := filepath.Join(dir, "machine.dtb")
		p.Files[path] = m.DTB
		args = append(args, "-dtb", path)
	}
	if m.NoDefaults {
		args = append(args, "-nodefaults")
	}
	p.Args = append(args, m.Extra...)

	who := fmt.Sprintf("(%s/%s, guest %s)", osname(host.OS), host.Arch, m.Arch)
	if accel == "tcg" {
		p.Notice = "software emulation: TCG " + who
	} else {
		p.Notice = "hardware acceleration: " + accel + " " + who
	}
	return p, nil
}

func def(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func cat(parts ...[]string) []string {
	var r []string
	for _, p := range parts {
		r = append(r, p...)
	}
	return r
}

// membytes converts a QEMU -m size (default unit M) to bytes.
func membytes(s string) (uint64, error) {
	unit := float64(1 << 20)
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'K', 'k':
			unit = 1 << 10
		case 'M', 'm':
			unit = 1 << 20
		case 'G', 'g':
			unit = 1 << 30
		case 'T', 't':
			unit = 1 << 40
		default:
			n++
		}
		s = s[:n-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) {
		return 0, fmt.Errorf("bad size %q", s)
	}
	return uint64(math.Round(f * unit)), nil
}
