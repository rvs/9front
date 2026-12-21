package qemu

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Boot is a kernel booted on a root that it mounts over virtio-9p,
// with an nvram and a network card, for the architectures that have a
// smoke test.  A zero field takes the default noted by it.
type Boot struct {
	Arch    string    // 386, amd64, arm64 or riscv64
	Kernel  string    // file to boot; arm64's is the .u beside it
	Root    string    // directory the kernel mounts as its root
	Nvram   string    // file of the nvram drive; Nvram's contents, written in Dir
	Service string    // the kernel's service= setting; terminal
	Args    string    // the kernel's command line, instead of the one the other fields make
	Mem     string    // RAM; 512M
	SMP     int       // CPUs; 1
	NoNet   bool      // no network card
	Accel   string    // tcg, kvm, hvf, nvmm or whpx; whatever the host runs
	Binary  string    // the qemu-system of the architecture
	Dir     string    // for arm64's boot parameters and the nvram
	Name    string    // their prefix; qemu
	Log     io.Writer // gets what the console prints, if not nil

	// CPUWait boots a cpu server that waits for its root on the
	// network, on the host's port 17019, instead of mounting Root.
	CPUWait bool
	// NetRoot, the IPv4 address of a 9P server on port 564 as the
	// guest reaches it, is mounted as the root over tcp instead of
	// Root.
	NetRoot string
	// RootSpec is the aname of NetRoot's tree, the main one if empty.
	RootSpec string
	// Display is none, vga for an x86 VGA window, or kitty or
	// kitty-uart for graphics in a kitty terminal on QEMU's standard
	// input and output: over a virtio serial port, or over the x86
	// COM2.
	Display    string
	KittyEmu   bool   // kitty's emulated keyboard; always on macOS
	KittyScale int    // kitty's scale, 1 to 8; the kernel's if 0
	Serial     string // where the console goes; stdio, or with kitty .qemu.console.log in Root
}

// Nvram is the nvram of the tests' machines: authid glenda, authdom
// front and the dp9ik key of the password glen||glenda, public test
// credentials, with no secstore or p9sk1 key.
//
//go:embed cpu.nvram
var Nvram []byte

// Kernel is the file, in a root, of the kernel that the machine boots
// by default.
func Kernel(arch string, cpuwait bool) (string, error) {
	base := map[string]string{"386": "9pc", "amd64": "9pc64", "arm64": "9qemu", "riscv64": "9rva23"}[arch]
	if base == "" {
		return "", fmt.Errorf("qemu: no architecture %q", arch)
	}
	if cpuwait {
		base += "cpuwait"
	}
	return filepath.Join(arch, base), nil
}

// Check refuses what the machines cannot do.
func (b Boot) Check() error {
	x86 := b.Arch == "386" || b.Arch == "amd64"
	kitty := b.Display == "kitty" || b.Display == "kitty-uart"
	switch {
	case b.Display != "" && b.Display != "vga" && !kitty:
		return fmt.Errorf("qemu: display %q is not vga, kitty or kitty-uart", b.Display)
	case b.Display == "vga" && !x86:
		return fmt.Errorf("qemu: display vga is for x86 kernels")
	case b.Display == "kitty-uart" && !x86:
		return fmt.Errorf("qemu: display kitty-uart needs an x86 COM2; use kitty on ARM64 or RISC-V")
	case b.CPUWait && b.Arch != "amd64" && b.Arch != "riscv64":
		return fmt.Errorf("qemu: cpuwait is available for amd64 and riscv64")
	case b.CPUWait && b.NoNet:
		return fmt.Errorf("qemu: cpuwait needs networking")
	case b.NetRoot != "" && (b.NoNet || b.CPUWait):
		return fmt.Errorf("qemu: a root on the network needs networking, and no cpuwait")
	case b.CPUWait && kitty:
		return fmt.Errorf("qemu: kitty needs a terminal kernel, not cpuwait")
	case (b.KittyEmu || b.KittyScale != 0) && !kitty:
		return fmt.Errorf("qemu: kitty_emu and kitty_scale need display kitty or kitty-uart")
	case b.KittyScale < 0 || b.KittyScale > 8:
		return fmt.Errorf("qemu: kitty_scale is an integer from 0 to 8")
	}
	return nil
}

// An arch is what differs between the machines: the qemu that runs
// them, and the board, the CPU and the firmware that emulation needs.
type arch struct {
	binary string
	board  []string
	cpu    []string
	bios   []string
}

var arches = map[string]arch{
	"386":   {binary: "qemu-system-x86_64"},
	"amd64": {binary: "qemu-system-x86_64"},
	"arm64": {
		binary: "qemu-system-aarch64",
		board:  []string{"-M", "virt,gic-version=3,highmem=off"},
		cpu:    []string{"-cpu", "cortex-a72"},
	},
	"riscv64": {
		binary: "qemu-system-riscv64",
		board:  []string{"-M", "virt"},
		cpu:    []string{"-cpu", "rv64,svpbmt=true,zicbom=true,sstc=true"},
		bios:   []string{"-bios", "default"},
	},
}

// Binary is the name of the qemu that runs guests of the architecture.
func Binary(arch string) (string, error) {
	a, ok := arches[arch]
	if !ok {
		return "", fmt.Errorf("qemu: no architecture %q", arch)
	}
	return a.binary, nil
}

func (b Boot) withDefaults() Boot {
	if b.Service == "" {
		b.Service = "terminal"
	}
	if b.Mem == "" {
		b.Mem = "512M"
	}
	if b.SMP == 0 {
		b.SMP = 1
	}
	if b.Name == "" {
		b.Name = "qemu"
	}
	return b
}

// Cmdline is the command that Start runs, with the files it needs made.
func (b Boot) Cmdline(ctx context.Context) ([]string, error) {
	a, ok := arches[b.Arch]
	if !ok {
		return nil, fmt.Errorf("qemu: no architecture %q", b.Arch)
	}
	if err := b.Check(); err != nil {
		return nil, err
	}
	b = b.withDefaults()
	if b.Binary == "" {
		b.Binary = a.binary
	}
	if b.Nvram == "" {
		var err error
		if b.Nvram, err = b.writeNvram(); err != nil {
			return nil, err
		}
	}
	kitty := strings.HasPrefix(b.Display, "kitty")
	serial := b.Serial
	switch {
	case serial != "":
	case kitty && b.Root == "":
		serial = "file:" + filepath.Join(b.Dir, ".qemu.console.log")
	case kitty:
		serial = "file:" + filepath.Join(b.Root, ".qemu.console.log")
	default:
		serial = "stdio"
	}
	cmdline := b.Args
	if cmdline == "" {
		cmdline = b.cmdline(kitty)
	}
	display := []string{"-display", "none"}
	if b.Display == "vga" {
		display = []string{"-vga", "std"}
	}
	args := slices.Concat([]string{"-m", b.Mem, "-smp", strconv.Itoa(b.SMP)}, display, []string{
		"-monitor", "none", "-serial", serial, "-no-reboot",
		"-drive", "file=" + b.Nvram + ",if=none,id=nvram,format=raw,readonly=on",
		"-device", "virtio-blk-pci,drive=nvram,disable-legacy=on",
	})
	switch {
	case b.Display == "kitty-uart":
		args = append(args, "-serial", "stdio")
	case kitty:
		// The x86 COM2 has no backend, as with kitty-uart.
		if b.Arch == "386" || b.Arch == "amd64" {
			args = append(args, "-serial", "null")
		}
		args = append(args, "-chardev", "stdio,id=kitty,signal=off",
			"-device", "virtio-serial-pci,id=kittyserial,disable-legacy=on,max_ports=2",
			"-device", "virtserialport,bus=kittyserial.0,chardev=kitty,nr=1,name=org.9front.kitty")
	}
	if b.Arch == "arm64" {
		// QEMU ignores -append for Plan 9 uImages: the kernel reads
		// its parameters where the loader puts them.
		ini, err := b.params(cmdline)
		if err != nil {
			return nil, err
		}
		args = append(args, "-kernel", strings.TrimSuffix(b.Kernel, ".u")+".u",
			"-device", "loader,file="+ini+",addr=0x40010000,force-raw=on")
	} else {
		args = append(args, "-kernel", b.Kernel, "-append", cmdline)
	}
	accel, cpu := b.Accel, a.cpu
	if accel == "" {
		accel, cpu = b.hardware(ctx, a, runtime.GOOS, runtime.GOARCH)
	}
	args = append(args, "-accel", accel)
	args = append(args, a.board...)
	args = append(args, cpu...)
	args = append(args, a.bios...)
	if !b.CPUWait && b.NetRoot == "" {
		args = append(args,
			"-fsdev", "local,id=root,path="+b.Root+",security_model=none",
			"-device", "virtio-9p-pci,fsdev=root,mount_tag=root,disable-legacy=on")
	}
	netdev := "user,id=net0"
	if b.CPUWait {
		netdev += ",hostfwd=tcp:127.0.0.1:17019-:17019"
	}
	if b.NoNet {
		args = append(args, "-nic", "none")
	} else {
		args = append(args,
			"-device", "virtio-net-pci,netdev=net0,mac=52:54:00:12:34:56,disable-legacy=on,romfile=",
			"-netdev", netdev)
	}
	return append([]string{b.Binary}, args...), nil
}

// cmdline is the kernel's command line that the fields make.
func (b Boot) cmdline(kitty bool) string {
	s := "console=0 user=glenda service=" + b.Service + " nobootprompt=virtio9p"
	switch {
	case b.CPUWait:
		s = "console=0 user=glenda service=cpu nobootprompt=cpuwait"
	case b.NetRoot != "":
		s = "console=0 user=glenda service=" + b.Service + " nobootprompt=tcp fs=" + b.NetRoot + " auth=" + b.NetRoot
		if b.RootSpec != "" {
			s += " rootspec=" + b.RootSpec
		}
	}
	s += " nvram=/dev/sdF0/data"
	switch {
	case b.Display == "kitty-uart":
		s += " kittyuart=1 monitor=kitty"
	case kitty:
		s += " kittyuart=virtserialport1 monitor=kitty"
	case b.Display == "vga":
		s += " monitor=vesa vgasize=1920x1080x32 mouseport=ps2intellimouse"
	}
	if kitty && b.KittyScale != 0 {
		s += " kittyscale=" + strconv.Itoa(b.KittyScale)
	}
	if kitty && (b.KittyEmu || runtime.GOOS == "darwin") {
		s += " kittyemu=1"
	}
	return s
}

// writeNvram writes Nvram in Dir for a machine that has no nvram file.
func (b Boot) writeNvram() (string, error) {
	if err := b.needDir("the nvram"); err != nil {
		return "", err
	}
	name := filepath.Join(b.Dir, b.Name+".nvram")
	return name, os.WriteFile(name, Nvram, 0644)
}

func (b Boot) needDir(what string) error {
	if b.Dir == "" {
		return fmt.Errorf("qemu: no Dir for %s of %s", what, b.Name)
	}
	return os.MkdirAll(b.Dir, 0755)
}

// Start boots b.  The machine is killed when ctx is done or on Close.
func (b Boot) Start(ctx context.Context) (*VM, error) {
	argv, err := b.Cmdline(ctx)
	if err != nil {
		return nil, err
	}
	return start(ctx, argv, b.Log)
}

// params writes the file that the arm64 loader puts in memory: the
// kernel's command line, a word to a line, and the RAM and the CPUs
// that the machine has.
func (b Boot) params(cmdline string) (string, error) {
	size, err := bytesOf(b.Mem)
	if err != nil {
		return "", err
	}
	if err := b.needDir("the parameters"); err != nil {
		return "", err
	}
	var s strings.Builder
	for _, w := range strings.Fields(cmdline) {
		s.WriteString(w + "\n")
	}
	fmt.Fprintf(&s, "*maxmem=%#x\n*ncpu=%d\n", 0x40000000+size, b.SMP)
	name := filepath.Join(b.Dir, b.Name+".ini")
	return name, os.WriteFile(name, []byte(s.String()), 0644)
}

// bytesOf is the size that QEMU's -m takes: a number and K, M, G or T,
// in MiB if it has none.
func bytesOf(mem string) (uint64, error) {
	unit := float64(1 << 20)
	num := mem
	if n := len(mem); n > 0 {
		switch mem[n-1] {
		case 'K', 'k':
			unit, num = 1<<10, mem[:n-1]
		case 'M', 'm':
			unit, num = 1<<20, mem[:n-1]
		case 'G', 'g':
			unit, num = 1<<30, mem[:n-1]
		case 'T', 't':
			unit, num = 1<<40, mem[:n-1]
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("qemu: cannot tell how much RAM %q is", mem)
	}
	return uint64(math.RoundToEven(f * unit)), nil
}

// hardware is the accelerator to use and the CPU to ask for with it:
// the host's, if it has one for the architecture and a machine
// initializes with it, else emulation.
func (b Boot) hardware(ctx context.Context, a arch, goos, goarch string) (string, []string) {
	hw := accelerator(goos, goarch, b.Arch)
	if hw == "" {
		return "tcg", a.cpu
	}
	cpu := []string{"-cpu", "host"}
	if (b.Arch == "386" || b.Arch == "amd64") && (hw == "whpx" || hw == "nvmm") {
		// Older QEMUs take -cpu host with KVM and HVF only.
		cpu = nil
	}
	// Support compiled in is not enough: start a paused machine.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := slices.Concat(a.board, cpu, a.bios, []string{"-accel", hw, "-m", "64M", "-smp", strconv.Itoa(b.SMP),
		"-S", "-nodefaults", "-display", "none", "-monitor", "none", "-serial", "none", "-qmp", "stdio"})
	cmd := exec.CommandContext(ctx, b.Binary, args...)
	cmd.Stdin = strings.NewReader(`{"execute":"qmp_capabilities"}` + "\n" + `{"execute":"quit"}` + "\n")
	if cmd.Run() != nil {
		return "tcg", a.cpu
	}
	return hw, cpu
}

// accelerator is the one that the host (goos, goarch) offers for
// guests of the architecture, if any.  Only a guest of the host's own
// architecture runs on one, and a 386 kernel on an amd64 host.  RISC-V
// raw kernels need the space that OpenSBI leaves, so they are
// emulated.
func accelerator(goos, goarch, guest string) string {
	if goarch != guest && !(goarch == "amd64" && guest == "386") {
		return ""
	}
	switch goos {
	case "linux":
		if guest != "riscv64" {
			return "kvm"
		}
	case "darwin":
		if goarch == "amd64" || goarch == "arm64" {
			return "hvf"
		}
	case "netbsd":
		if goarch == "386" || goarch == "amd64" {
			return "nvmm"
		}
	case "windows":
		if goarch == "386" || goarch == "amd64" || goarch == "arm64" {
			return "whpx"
		}
	}
	return ""
}
