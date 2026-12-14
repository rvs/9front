package qemu

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	v, err := Boot{Arch: "386", Binary: fake(t), Kernel: "k", Accel: "tcg"}.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.Timeout = 10 * time.Second
	if _, err := v.Want("bootargs is"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.Stderr(), "args: -m 512M") {
		t.Errorf("stderr %q", v.Stderr())
	}
}

// launcher is .github/ci/qemu of the checkout that holds this package.
func launcher(t *testing.T) (repo string) {
	t.Helper()
	d, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for ; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".github/ci/qemu")); err == nil {
			return d
		}
	}
	t.Skip("no .github/ci/qemu above the package")
	return ""
}

// TestLauncher checks that Boot runs what the launcher does, flag for
// flag, for every architecture, emulated and on hardware.
func TestLauncher(t *testing.T) {
	repo := launcher(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip(err)
	}
	bin := t.TempDir()
	for _, n := range []string{"qemu-system-x86_64", "qemu-system-aarch64", "qemu-system-riscv64"} {
		probing(t, bin, n)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, c := range []struct {
		arch, kernel string
		smp          int
		mem, service string
		nonet        bool
		probe        string
	}{
		{"386", "386/9pc", 1, "", "cpu", false, "1"},
		{"386", "386/9pc", 1, "", "cpu", false, "0"},
		{"amd64", "amd64/9pc64", 1, "", "cpu", false, "1"},
		{"amd64", "amd64/9pc64cpuwait", 1, "", "cpu", false, "0"},
		{"amd64", "amd64/9pc64", 2, "1G", "terminal", true, "0"},
		{"arm64", "arm64/9qemu", 1, "", "cpu", false, "1"},
		{"arm64", "arm64/9qemu", 1, "", "cpu", false, "0"},
		{"arm64", "arm64/9qemu", 4, "2G", "terminal", true, "1"},
		{"riscv64", "riscv64/9rva23", 1, "", "cpu", false, "1"},
		{"riscv64", "riscv64/9rva23cpuwait", 1, "", "cpu", false, "0"},
		{"riscv64", "riscv64/9maxion", 2, "1G", "terminal", true, "1"},
	} {
		root, godir := t.TempDir(), t.TempDir()
		out := filepath.Join(t.TempDir(), "argv")
		t.Setenv("PROBE", c.probe)
		t.Setenv("OUT", out)
		args := []string{"-" + c.arch, "-smp", strconv.Itoa(c.smp)}
		if c.nonet {
			args = append(args, "-nonet")
		}
		cmd := exec.Command(filepath.Join(repo, ".github/ci/qemu"), args...)
		cmd.Env = append(os.Environ(), "ROOT="+root, "KERNEL="+filepath.Join(root, c.kernel), "SERVICE="+c.service, "MEM="+c.mem)
		if c.mem == "" {
			cmd.Env = append(cmd.Env, "MEM=512M")
		}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: the launcher: %v: %s", c.kernel, err, b)
			continue
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Errorf("%s: %v", c.kernel, err)
			continue
		}
		// The fake writes the arguments, not the name of the qemu.
		want := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		boot := Boot{Arch: c.arch, Kernel: filepath.Join(root, c.kernel), Root: root, Service: c.service, Mem: c.mem, SMP: c.smp, NoNet: c.nonet,
			Nvram: filepath.Join(repo, ".github/ci/cpu.nvram"), Dir: godir, Name: ".qemu"}
		boot.Binary = filepath.Join(bin, arches[c.arch].binary)
		got, err := boot.Cmdline(context.Background())
		if err != nil {
			t.Errorf("%s: %v", c.kernel, err)
			continue
		}
		got = got[1:]
		for i := range got {
			got[i] = strings.ReplaceAll(got[i], godir, root)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s with probe %s:\n   Boot %s\nlauncher %s", c.kernel, c.probe, strings.Join(got, " "), strings.Join(want, " "))
		}
		if c.arch == "arm64" {
			a, _ := os.ReadFile(filepath.Join(godir, ".qemu.ini"))
			b, _ := os.ReadFile(filepath.Join(root, ".qemu.ini"))
			if len(a) == 0 || string(a) != string(b) {
				t.Errorf("%s: parameters %q, the launcher's %q", c.kernel, a, b)
			}
		}
	}
}
