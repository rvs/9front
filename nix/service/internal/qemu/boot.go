package qemu

import (
	"context"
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
// with the CI's nvram and a network card: the machine that
// .github/ci/qemu makes, for each of the architectures that have a
// smoke test.  A zero field takes the default noted by it.
type Boot struct {
	Arch    string    // 386, amd64, arm64 or riscv64
	Kernel  string    // file to boot; arm64's is the .u beside it
	Root    string    // directory the kernel mounts as its root
	Nvram   string    // file of the nvram drive, .github/ci/cpu.nvram
	Service string    // the kernel's service= setting; terminal
	Args    string    // the kernel's command line, instead of the one Service and the nvram make
	Mem     string    // RAM; 512M
	SMP     int       // CPUs; 1
	NoNet   bool      // no network card
	Accel   string    // tcg, kvm, hvf, nvmm or whpx; whatever the host runs
	Binary  string    // the qemu-system of the architecture
	Dir     string    // for arm64's boot parameters
	Name    string    // their prefix; qemu
	Log     io.Writer // gets what the console prints, if not nil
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
	b = b.withDefaults()
	if b.Binary == "" {
		b.Binary = a.binary
	}
	cmdline := b.Args
	if cmdline == "" {
		cmdline = "console=0 user=glenda service=" + b.Service + " nobootprompt=virtio9p nvram=/dev/sdF0/data"
	}
	args := []string{
		"-m", b.Mem, "-smp", strconv.Itoa(b.SMP), "-display", "none", "-monitor", "none", "-serial", "stdio", "-no-reboot",
		"-drive", "file=" + b.Nvram + ",if=none,id=nvram,format=raw,readonly=on",
		"-device", "virtio-blk-pci,drive=nvram,disable-legacy=on",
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
	args = append(args,
		"-fsdev", "local,id=root,path="+b.Root+",security_model=none",
		"-device", "virtio-9p-pci,fsdev=root,mount_tag=root,disable-legacy=on")
	if b.NoNet {
		args = append(args, "-nic", "none")
	} else {
		args = append(args,
			"-device", "virtio-net-pci,netdev=net0,mac=52:54:00:12:34:56,disable-legacy=on,romfile=",
			"-netdev", "user,id=net0")
	}
	return append([]string{b.Binary}, args...), nil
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
	if b.Dir == "" {
		return "", fmt.Errorf("qemu: no Dir for the parameters of %s", b.Name)
	}
	if err := os.MkdirAll(b.Dir, 0755); err != nil {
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
