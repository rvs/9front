package qtest

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"bvflab/internal/expect"
	"bvflab/internal/qemu"
)

var (
	root    = flag.String("root", os.Getenv("QTEST_ROOT"), "directory with riscv64/<kernel>, the kernels to boot")
	roots   = flag.String("roots", os.Getenv("QTEST_ROOTS"), "directory with root-<arch>.tar.gz, the complete roots that the CI packs, for TestSmoke and the tests of nixy boot")
	keep    = flag.String("keep", os.Getenv("QTEST_KEEP"), "directory for the console logs, device trees and ELFs")
	qemudir = flag.String("qemudir", os.Getenv("QTEST_QEMUDIR"), "directory with the qemu-system-* to run; the PATH's if empty")
	strict  = flag.Bool("strict", os.Getenv("QTEST_STRICT") != "", "fail, not skip, a test whose tools or files are missing")
	vms     = flag.Int("vms", envInt("QTEST_VMS"), "machines running at once; 0 is half the CPUs, at most 4")
)

func envInt(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return n
}

var (
	slotsOnce sync.Once
	slots     chan struct{}
)

// slot waits until fewer than -vms machines run, and holds its place
// until the test is over.  A hart that the host does not run for a
// while misses what the others print, and a test waiting in vain for it
// is no test of the kernel.
func slot(t *testing.T) {
	slotsOnce.Do(func() {
		n := *vms
		if n <= 0 {
			n = min(4, max(1, runtime.NumCPU()/2))
		}
		slots = make(chan struct{}, n)
	})
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

// The kernels: riscv64/<name> in the CI's tarball.
const (
	rva23         = "9rva23"
	rva23cpuwait  = "9rva23cpuwait"
	rva20         = "9rva20"
	maxion        = "9maxion"
	maxioncpuwait = "9maxioncpuwait"
)

// DTS is the device tree source a machine's DTS function edits.
type DTS = qemu.DTS

// C is the console of a test.  The embedded expect.C has Want, WantNot,
// Send, RC, Run, Has and Lacks.
type C struct {
	*expect.C
	t *testing.T
}

// need skips the test, or fails it under -strict.
func need(t *testing.T, format string, args ...any) {
	t.Helper()
	if *strict {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// needfile is need for a file that must exist.
func needfile(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Stat(name); err != nil {
		need(t, "%v", err)
	}
}

// qemubin is the qemu-system that runs the guests of the architecture:
// the one in -qemudir, or else the PATH's.
func qemubin(arch string) string {
	name, err := qemu.Binary(arch)
	if err != nil {
		panic(err)
	}
	if *qemudir != "" {
		return filepath.Join(*qemudir, name)
	}
	return name
}

var (
	qemuMu   sync.Mutex
	qemuErrs = map[string]error{}
)

// qemuUsable says whether the qemu of the architecture is one that the
// tests can use.  The CPU properties and machine options of the RISC-V
// tests came with 8.2, and older ones fail every test on an option they
// do not know; the other architectures take any.
func qemuUsable(arch string) error {
	bin := qemubin(arch)
	qemuMu.Lock()
	defer qemuMu.Unlock()
	err, ok := qemuErrs[bin]
	if !ok {
		err = checkQEMU(bin, arch == "riscv64")
		qemuErrs[bin] = err
	}
	return err
}

func checkQEMU(bin string, recent bool) error {
	if _, err := exec.LookPath(bin); err != nil {
		return err
	}
	if !recent {
		return nil
	}
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		return fmt.Errorf("%s --version: %v", bin, err)
	}
	major, minor, ok := qemuVersion(string(out))
	if !ok {
		first, _, _ := strings.Cut(string(out), "\n")
		return fmt.Errorf("%s: cannot tell its version from %q", bin, first)
	}
	if major < 8 || major == 8 && minor < 2 {
		return fmt.Errorf("%s is QEMU %d.%d, the tests need 8.2 or later (-qemudir names another)", bin, major, minor)
	}
	return nil
}

// qemuVersion reads the first line of qemu's --version.
func qemuVersion(out string) (major, minor int, ok bool) {
	v, found := strings.CutPrefix(out, "QEMU emulator version ")
	if !found {
		return 0, 0, false
	}
	n, err := fmt.Sscanf(v, "%d.%d", &major, &minor)
	return major, minor, err == nil && n == 2
}

// boot starts the machine m on the named kernel and returns its
// console.  The machine is killed when the test ends; if the test
// failed, the end of the console is logged.  The test runs in parallel
// with the others, as many as go test's -parallel allows.
func boot(t *testing.T, kernel string, m qemu.Machine) *C {
	t.Helper()
	t.Parallel()
	return start(t, kernel, m)
}

// bootalone is boot for a test that measures how the harts share the
// CPU: it runs on its own, before the parallel tests.
func bootalone(t *testing.T, kernel string, m qemu.Machine) *C {
	t.Helper()
	return start(t, kernel, m)
}

func start(t *testing.T, kernel string, m qemu.Machine) *C {
	t.Helper()
	if *root == "" {
		need(t, "no kernels: give -root or set QTEST_ROOT")
	}
	usable(t, "riscv64", m.DTS != nil)
	// The stat also tells go test's cache when the kernel is new.
	m.Kernel = filepath.Join(*root, "riscv64", kernel)
	if _, err := os.Stat(m.Kernel); err != nil {
		t.Fatal(err)
	}
	m.Binary = qemubin("riscv64")
	vm := run(t, func(name, dir string, log io.Writer) (*qemu.VM, error) {
		m.Name, m.Dir, m.Log = name, dir, log
		return m.Start(t.Context())
	})
	return &C{expect.NewC(t, vm.Session), t}
}

// usable skips the test, or fails it under -strict, unless the tools
// that it needs are there: the qemu of the architecture, and dtc if the
// test edits a device tree.
func usable(t *testing.T, arch string, dtc bool) {
	t.Helper()
	if err := qemuUsable(arch); err != nil {
		need(t, "%v", err)
	}
	if dtc {
		if _, err := exec.LookPath("dtc"); err != nil {
			need(t, "%v", err)
		}
	}
}

// run starts a machine with start, which is given the name of the test
// for the files it makes, the directory for them and where to log the
// console.  The machine is killed when the test ends; if the test
// failed, the end of its console is logged.
func run(t *testing.T, start func(name, dir string, log io.Writer) (*qemu.VM, error)) *qemu.VM {
	t.Helper()
	name := strings.ReplaceAll(t.Name(), "/", "-")
	dir := t.TempDir()
	var log io.Writer
	if *keep != "" {
		dir = *keep
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		log = f
	}
	slot(t)
	vm, err := start(name, dir, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		vm.Close()
		if t.Failed() {
			t.Logf("%s\n--- console ---\n%s\n--- qemu said ---\n%s",
				strings.Join(vm.Cmd, " "), strings.ReplaceAll(vm.Console(), "\r", ""), vm.Stderr())
		}
	})
	return vm
}

// reg is the property that dtc prints for a node's address and size,
// in two cells each.
func reg(addr, size uint64) string {
	return fmt.Sprintf("reg = <0x%02x 0x%x 0x%02x 0x%x>;", addr>>32, uint32(addr), size>>32, uint32(size))
}

// ram is a /memory node.
func ram(addr, size uint64) string {
	return fmt.Sprintf("\tmemory@%x {\n\t\tdevice_type = \"memory\";\n\t\t%s\n\t};", addr, reg(addr, size))
}

// shrink makes the RAM of a machine with mem bytes of it, which starts
// at 0x80000000, size bytes.
func shrink(d *DTS, mem, size uint64) {
	d.Replace(reg(0x80000000, mem), reg(0x80000000, size))
}

// virtioNet is a PCIe network card on QEMU's user network.
var virtioNet = []string{"-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0,disable-legacy=on,romfile="}

// noext is the CPU of the Maxion: none of the extensions that 9rva23
// needs.
const noext = "rv64,svpbmt=false,zicbom=false,sstc=false"

// dhcp configures the network card from QEMU's DHCP server.
func dhcp(c *C) {
	c.t.Helper()
	c.Run(`bind -a '#I' /net; bind -a '#l0' /net`)
	c.Run(`ip/ipconfig ether /net/ether0`)
	c.Has(`cat /net/ndb`, "ip=10.0.2.15")
}

// memory checks that the kernel counts more than lo and at most hi
// bytes of RAM.
func memory(c *C, lo, hi uint64) {
	c.t.Helper()
	c.Has(fmt.Sprintf(`awk '$2 == "memory" { if($1 > %d && $1 <= %d) print "memory ok"; else print "memory " $1 }' /dev/swap`, lo, hi), "memory ok")
}

// userpages checks that a 16 MiB string can be built, searched and
// counted in user pages.
func userpages(c *C) {
	c.t.Helper()
	c.Has(`awk 'BEGIN { s = "0123456789abcdef"; for(i = 0; i < 20; i++) s = s s; print length(s), gsub(/0123456789abcdef/, "", s) }'`, "16777216 1048576")
}

// harts checks that the first and the last of n harts run.
func harts(c *C, n int) {
	c.t.Helper()
	c.Has(`cat /dev/sysstat`, fmt.Sprintf("%11d ", 0), fmt.Sprintf("%11d ", n-1))
}
