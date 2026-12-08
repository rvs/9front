// Package qemutest boots a riscv64 kernel in QEMU's virt machine once
// per test and drives its console, as the CI's qemutest.sh and
// qemutest.exp did: each test may change the machine and its device
// tree, and its script waits for what the kernel prints and runs
// commands in the ramdisk shell.
package qemutest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"bvflab/internal/expect"
	"bvflab/internal/qemu"
)

// A Test is one boot.  The zero values of the machine's fields are the
// defaults: QEMU's virt with 1 GiB, one RVA23 hart, console=0.
type Test struct {
	Name string // e.g. aia or rva20/smoke
	Doc  string // what it shows
	// Kernel is the name of the kernel the test is for: 9rva23 if
	// empty.
	Kernel string

	Board  string // QEMU -M; virt if empty
	SMP    int
	Mem    string
	CPU    string
	Append string // the kernel command line
	// LoadAddr is where the kernel is loaded instead of 2 MiB into RAM.
	LoadAddr uint64
	QEMU     []string // more QEMU arguments
	// DTS, if not nil, edits the source of QEMU's own device tree, to
	// boot with instead.  It needs dtc.
	DTS Edit

	Script func(c *C)
}

// The defaults.
const (
	DefaultCPU    = "rv64,svpbmt=true,zicbom=true,sstc=true"
	DefaultMem    = "1G"
	DefaultAppend = "console=0"
)

// Net is a virtio network card on PCIe, as QEMUARGS.
var Net = []string{"-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0,disable-legacy=on,romfile="}

// Machine is the QEMU machine for t booting kernel.
func (t *Test) Machine(kernel string) qemu.Machine {
	smp := 1
	if t.SMP != 0 {
		smp = t.SMP
	}
	return qemu.Machine{
		Arch:       "riscv64",
		Kernel:     kernel,
		Board:      def(t.Board, "virt"),
		SMP:        fmt.Sprint(smp),
		Mem:        def(t.Mem, DefaultMem),
		CPU:        def(t.CPU, DefaultCPU),
		BootArgs:   []string{def(t.Append, DefaultAppend)},
		LoadAddr:   t.LoadAddr,
		NoDefaults: true,
		Extra:      t.QEMU,
	}
}

func def(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// WantTimeout bounds each wait for the console.
var WantTimeout = 60 * time.Second

// Result is how a test went.
type Result struct {
	Name string
	Err  error // nil if it passed
}

// Run boots kernel for t and runs its script.  The console log is
// out/NAME.log; the device tree's steps are out/NAME.base.dtb,
// out/NAME.dts and out/NAME.d/machine.dtb, and a kernel wrapped for its
// load address is out/NAME.d/kernel.elf.
func Run(ctx context.Context, t *Test, kernel, out string) Result {
	r := Result{Name: t.Name}
	base := filepath.Join(out, t.Name)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		r.Err = err
		return r
	}
	log, err := os.Create(base + ".log")
	if err != nil {
		r.Err = err
		return r
	}
	defer log.Close()
	r.Err = run(ctx, t, kernel, base, log)
	if r.Err != nil {
		fmt.Fprintf(log, "\nFAIL: %v\n", r.Err)
	} else {
		fmt.Fprintf(log, "\nPASS\n")
	}
	return r
}

// QEMU is the program for qemu-system-riscv64.
var QEMU = "qemu-system-riscv64"

func run(ctx context.Context, t *Test, kernel, base string, log io.Writer) error {
	m := t.Machine(kernel)
	if t.DTS != nil {
		dtb, err := deviceTree(ctx, m, t.DTS, base)
		if err != nil {
			return err
		}
		m.DTB = dtb
	}
	p, err := m.Plan(qemu.Host{}, nil, base+".d")
	if err != nil {
		return err
	}
	p.Qemu = QEMU
	if err := p.Prepare(); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := p.Command(ctx)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outr, outw := io.Pipe()
	cmd.Stdout, cmd.Stderr = outw, outw
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		cmd.Wait()
		outw.Close()
	}()
	defer func() {
		cancel()
		in.Close()
		io.Copy(io.Discard, outr)
	}()

	s := expect.New(outr, in)
	defer s.Close()
	s.Timeout = WantTimeout
	s.Log = log
	return expect.Script(s, t.Script)
}

// deviceTree dumps QEMU's own device tree for m, edits its source and
// compiles it, keeping each step in base.base.dtb, base.dts, base.dtb.
func deviceTree(ctx context.Context, m qemu.Machine, e Edit, base string) ([]byte, error) {
	dump := base + ".base.dtb"
	args := []string{"-M", m.Board + ",dumpdtb=" + dump, "-smp", m.SMP, "-m", m.Mem, "-cpu", m.CPU, "-display", "none"}
	args = append(args, m.Extra...)
	if out, err := exec.CommandContext(ctx, QEMU, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("dumping the device tree: %v: %s", err, bytes.TrimSpace(out))
	}
	src, err := dtc(ctx, "dtb", "dts", dump)
	if err != nil {
		return nil, err
	}
	src = []byte(e(string(src)))
	if err := os.WriteFile(base+".dts", src, 0o644); err != nil {
		return nil, err
	}
	return dtc(ctx, "dts", "dtb", base+".dts")
}

func dtc(ctx context.Context, from, to, file string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "dtc", "-q", "-I", from, "-O", to, file)
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("dtc %s: %v: %s", file, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return b, nil
}

// C is a test's console.
type C = expect.C
