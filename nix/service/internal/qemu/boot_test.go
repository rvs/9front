package qemu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBootCmdline(t *testing.T) {
	const common = "-m 512M -smp 1 -display none -monitor none -serial stdio -no-reboot" +
		" -drive file=/n/cpu.nvram,if=none,id=nvram,format=raw,readonly=on -device virtio-blk-pci,drive=nvram,disable-legacy=on"
	const cmdline = "console=0 user=glenda service=cpu nobootprompt=virtio9p nvram=/dev/sdF0/data"
	const devices = " -fsdev local,id=root,path=/r,security_model=none -device virtio-9p-pci,fsdev=root,mount_tag=root,disable-legacy=on" +
		" -device virtio-net-pci,netdev=net0,mac=52:54:00:12:34:56,disable-legacy=on,romfile= -netdev user,id=net0"
	dir := t.TempDir()
	for _, c := range []struct {
		arch, kernel, want string
	}{
		{"386", "/r/386/9pc", "qemu-system-x86_64 " + common + " -kernel /r/386/9pc -append " + cmdline + " -accel tcg" + devices},
		{"amd64", "/r/amd64/9pc64", "qemu-system-x86_64 " + common + " -kernel /r/amd64/9pc64 -append " + cmdline + " -accel tcg" + devices},
		{"arm64", "/r/arm64/9qemu", "qemu-system-aarch64 " + common + " -kernel /r/arm64/9qemu.u -device loader,file=" + dir + "/qemu.ini,addr=0x40010000,force-raw=on" +
			" -accel tcg -M virt,gic-version=3,highmem=off -cpu cortex-a72" + devices},
		{"arm64", "/r/arm64/9qemu.u", "qemu-system-aarch64 " + common + " -kernel /r/arm64/9qemu.u -device loader,file=" + dir + "/qemu.ini,addr=0x40010000,force-raw=on" +
			" -accel tcg -M virt,gic-version=3,highmem=off -cpu cortex-a72" + devices},
		{"riscv64", "/r/riscv64/9rva23", "qemu-system-riscv64 " + common + " -kernel /r/riscv64/9rva23 -append " + cmdline +
			" -accel tcg -M virt -cpu rv64,svpbmt=true,zicbom=true,sstc=true -bios default" + devices},
	} {
		argv, err := Boot{Arch: c.arch, Kernel: c.kernel, Root: "/r", Nvram: "/n/cpu.nvram", Service: "cpu", Accel: "tcg", Dir: dir}.Cmdline(context.Background())
		if err != nil {
			t.Errorf("%s: %v", c.arch, err)
			continue
		}
		if got := strings.Join(argv, " "); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.arch, got, c.want)
		}
	}
}

func TestBootOptions(t *testing.T) {
	argv, err := Boot{Arch: "amd64", Kernel: "k", Root: "/r", Nvram: "/n", Mem: "1G", SMP: 2, NoNet: true, Accel: "kvm", Binary: "q"}.Cmdline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := " " + strings.Join(argv, " ") + " "
	for _, w := range []string{" q -m 1G -smp 2 ", " service=terminal ", " -accel kvm ", " -nic none "} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in%s", w, got)
		}
	}
	if strings.Contains(got, "virtio-net") {
		t.Errorf("a network card in%s", got)
	}
	if _, err := (Boot{Arch: "mips", Kernel: "k"}).Cmdline(context.Background()); err == nil {
		t.Error("booted an architecture without a machine")
	}
	if _, err := (Boot{Arch: "arm64", Kernel: "k"}).Cmdline(context.Background()); err == nil {
		t.Error("no Dir for the parameters of an arm64 kernel")
	}
	if _, err := (Boot{Arch: "arm64", Kernel: "k", Mem: "lots", Dir: t.TempDir()}).Cmdline(context.Background()); err == nil {
		t.Error("booted with a RAM size it cannot read")
	}
}

func TestBootArgsReplaceTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	argv, err := Boot{Arch: "amd64", Kernel: "k", Root: "/r", Nvram: "/n", Service: "cpu", Accel: "tcg", Args: "console=0 x=1"}.Cmdline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := " " + strings.Join(argv, " ") + " "
	if !strings.Contains(got, " -append console=0 x=1 ") || strings.Contains(got, "service=") {
		t.Errorf("command line:%s", got)
	}
	if _, err := (Boot{Arch: "arm64", Kernel: "k", Accel: "tcg", Dir: dir, Name: "x", Args: "console=0 x=1"}).Cmdline(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "x.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "console=0\nx=1\n*maxmem=0x60000000\n*ncpu=1\n"; string(b) != want {
		t.Errorf("parameters %q, want %q", b, want)
	}
}

func TestBootParams(t *testing.T) {
	dir := t.TempDir()
	if _, err := (Boot{Arch: "arm64", Kernel: "k", Mem: "1G", SMP: 4, Service: "cpu", Accel: "tcg", Dir: dir, Name: "x"}).Cmdline(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "x.ini"))
	if err != nil {
		t.Fatal(err)
	}
	want := "console=0\nuser=glenda\nservice=cpu\nnobootprompt=virtio9p\nnvram=/dev/sdF0/data\n*maxmem=0x80000000\n*ncpu=4\n"
	if string(b) != want {
		t.Errorf("parameters %q, want %q", b, want)
	}
}

func TestBytesOf(t *testing.T) {
	for _, c := range []struct {
		mem  string
		want uint64
		ok   bool
	}{
		{"512M", 512 << 20, true},
		{"512m", 512 << 20, true},
		{"1G", 1 << 30, true},
		{"64K", 64 << 10, true},
		{"2T", 2 << 40, true},
		{"2048", 2048 << 20, true},
		{"1.5G", 3 << 29, true},
		{"", 0, false},
		{"G", 0, false},
		{"lots", 0, false},
		{"-1G", 0, false},
	} {
		got, err := bytesOf(c.mem)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("bytesOf(%q) = %d, %v; want %d, ok %v", c.mem, got, err, c.want, c.ok)
		}
	}
}

func TestAccelerator(t *testing.T) {
	for _, c := range []struct{ goos, goarch, guest, want string }{
		{"linux", "amd64", "amd64", "kvm"},
		{"linux", "amd64", "386", "kvm"},
		{"linux", "386", "386", "kvm"},
		{"linux", "arm64", "arm64", "kvm"},
		{"linux", "amd64", "arm64", ""},
		{"linux", "arm64", "amd64", ""},
		{"linux", "amd64", "riscv64", ""},
		{"linux", "riscv64", "riscv64", ""},
		{"darwin", "arm64", "arm64", "hvf"},
		{"darwin", "amd64", "amd64", "hvf"},
		{"darwin", "amd64", "386", "hvf"},
		{"darwin", "arm64", "amd64", ""},
		{"netbsd", "amd64", "amd64", "nvmm"},
		{"netbsd", "arm64", "arm64", ""},
		{"windows", "amd64", "386", "whpx"},
		{"windows", "arm64", "arm64", "whpx"},
		{"freebsd", "amd64", "amd64", ""},
	} {
		if got := accelerator(c.goos, c.goarch, c.guest); got != c.want {
			t.Errorf("accelerator(%s, %s, %s) = %q, want %q", c.goos, c.goarch, c.guest, got, c.want)
		}
	}
}

// probing writes a qemu that exits with the status in $PROBE when it is
// asked to start paused, as the probe for an accelerator does, and
// otherwise writes its arguments, one to a line, to $OUT.
func probing(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	script := `#!/bin/sh
case " $* " in
*" -S "*) exit ${PROBE:-1} ;;
esac
for a; do echo "$a"; done >"$OUT"
`
	if err := os.WriteFile(p, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBootHardware(t *testing.T) {
	q := probing(t, t.TempDir(), "qemu-system-x86_64")
	boot := Boot{Arch: "amd64", Kernel: "k", Root: "/r", Nvram: "/n", Binary: q}
	a := arches["amd64"]
	for _, c := range []struct {
		probe, goos, goarch, accel, cpu string
	}{
		{"0", "linux", "amd64", "kvm", "-cpu host"},
		{"1", "linux", "amd64", "tcg", ""},
		{"0", "linux", "arm64", "tcg", ""},
		{"0", "darwin", "amd64", "hvf", "-cpu host"},
		{"0", "windows", "amd64", "whpx", ""},
		{"0", "netbsd", "amd64", "nvmm", ""},
	} {
		t.Setenv("PROBE", c.probe)
		accel, cpu := boot.hardware(context.Background(), a, c.goos, c.goarch)
		if accel != c.accel || strings.Join(cpu, " ") != c.cpu {
			t.Errorf("probe %s on %s/%s: %s %q, want %s %q", c.probe, c.goos, c.goarch, accel, cpu, c.accel, c.cpu)
		}
	}
	// A machine that does not start is emulated, with the emulated CPU.
	t.Setenv("PROBE", "1")
	accel, cpu := (Boot{Arch: "arm64", Binary: probing(t, t.TempDir(), "qemu-system-aarch64")}).hardware(context.Background(), arches["arm64"], "linux", "arm64")
	if accel != "tcg" || strings.Join(cpu, " ") != "-cpu cortex-a72" {
		t.Errorf("arm64 that does not start: %s %q", accel, cpu)
	}
}

func TestBootStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	v, err := Boot{Arch: "386", Binary: fake(t), Kernel: "k", Accel: "tcg", Dir: t.TempDir()}.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.Timeout = 10 * time.Second
	if _, err := v.Want("bootargs is"); err != nil {
		t.Fatal(err)
	}
	// qemu's standard error is copied apart from its output.
	for i := 0; i < 50 && !strings.Contains(v.Stderr(), "args: -m 512M"); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(v.Stderr(), "args: -m 512M") {
		t.Errorf("stderr %q", v.Stderr())
	}
}

// A launcherCase is a command of the shell launcher that the CI had,
// and what it ran: the arguments of its qemu, with the root as ROOT and
// the nvram as NVRAM, and arm64's boot parameters; or its error.
type launcherCase struct {
	Name, Arch, Probe, Env, Args string
	Argv                         []string
	Ini, Error                   string
}

// boot is the Boot of the launcher's flags and environment.
func (c launcherCase) boot() (Boot, bool) {
	b := Boot{Root: "ROOT", Nvram: "NVRAM", Name: ".qemu"}
	for _, kv := range strings.Fields(c.Env) {
		k, v, _ := strings.Cut(kv, "=")
		v = strings.ReplaceAll(v, "ROOT", b.Root)
		switch k {
		case "SERVICE":
			b.Service = v
		case "MEM":
			b.Mem = v
		case "KERNEL":
			b.Kernel = v
		case "SERIAL":
			b.Serial = v
		}
	}
	args := strings.Fields(c.Args)
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-smp":
			i++
			b.SMP, _ = strconv.Atoi(args[i])
		case a == "-nonet":
			b.NoNet = true
		case a == "-cpuwait":
			b.CPUWait = true
		case a == "-emu":
			b.KittyEmu = true
		case a == "-vga" || a == "-kitty" || a == "-kitty-uart":
			if b.Display != "" {
				return b, false
			}
			b.Display = a[1:]
		case a == "-x" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-"):
			i++
			b.KittyScale, _ = strconv.Atoi(args[i])
		case a == "-x":
			b.KittyScale = 1
		case strings.HasPrefix(a, "-x"):
			b.KittyScale, _ = strconv.Atoi(a[2:])
		default:
			b.Arch = a[1:]
		}
	}
	if b.Kernel == "" {
		k, err := Kernel(b.Arch, b.CPUWait)
		if err != nil {
			k = "none"
		}
		b.Kernel = filepath.Join(b.Root, k)
	}
	return b, true
}

// TestLauncher checks that Boot runs what the CI's shell launcher ran,
// flag for flag, for every architecture, emulated and on hardware, and
// refuses what it refused.  The cases are its commands on linux/amd64.
func TestLauncher(t *testing.T) {
	f, err := os.ReadFile("testdata/launcher.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []launcherCase
	if err := json.Unmarshal(f, &cases); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, n := range []string{"qemu-system-x86_64", "qemu-system-aarch64", "qemu-system-riscv64"} {
		probing(t, bin, n)
	}
	hw := runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
	for _, c := range cases {
		what := fmt.Sprintf("%s (%s %s, probe %s)", c.Name, c.Env, c.Args, c.Probe)
		b, ok := c.boot()
		if !ok {
			// One Display cannot be two, as the launcher's flags could.
			continue
		}
		if c.Probe == "0" && !hw {
			continue
		}
		t.Setenv("PROBE", c.Probe)
		b.Dir = t.TempDir()
		b.Binary = filepath.Join(bin, arches[b.Arch].binary)
		got, err := b.Cmdline(context.Background())
		if c.Error != "" {
			if err == nil {
				t.Errorf("%s: no error; the launcher said %s", what, c.Error)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		got = got[1:]
		for i := range got {
			got[i] = strings.ReplaceAll(got[i], b.Dir, b.Root)
		}
		if !slices.Equal(got, c.Argv) {
			t.Errorf("%s:\n    Boot %s\nlauncher %s", what, strings.Join(got, " "), strings.Join(c.Argv, " "))
		}
		if b.Arch == "arm64" {
			ini, _ := os.ReadFile(filepath.Join(b.Dir, ".qemu.ini"))
			if string(ini) != c.Ini {
				t.Errorf("%s: parameters %q, the launcher's %q", what, ini, c.Ini)
			}
		}
	}
}
