// Package qemu starts the QEMU machines of the kernel tests from Go: a
// Boot is a kernel on its root, as the smoke tests boot it on any of the
// four architectures; a Machine is a RISC-V machine described by a few
// settings, its device tree edited from the machine's own.  The console
// of either is driven with package expect.
package qemu

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"

	"bvflab/internal/expect"
)

// A Machine is a QEMU RISC-V machine for a kernel test.  A zero field
// takes the default noted by it.
type Machine struct {
	Kernel string     // file to boot
	Board  string     // -M; virt
	SMP    int        // harts; 1
	Mem    string     // RAM; 1G
	CPU    string     // -cpu; rv64,svpbmt=true,zicbom=true,sstc=true
	Bios   string     // firmware; default
	Args   []string   // more qemu arguments
	Append string     // kernel command line; console=0
	LoadAt uint64     // physical address to load the kernel at, if not QEMU's
	DTS    func(*DTS) // edits the device tree of the machine, if not nil
	Binary string     // qemu-system-riscv64
	Dir    string     // for the files made: device trees and the kernel's ELF
	Name   string     // their prefix
	Log    io.Writer  // gets what the console prints, if not nil
}

func (m Machine) withDefaults() Machine {
	if m.Board == "" {
		m.Board = "virt"
	}
	if m.SMP == 0 {
		m.SMP = 1
	}
	if m.Mem == "" {
		m.Mem = "1G"
	}
	if m.CPU == "" {
		m.CPU = "rv64,svpbmt=true,zicbom=true,sstc=true"
	}
	if m.Bios == "" {
		m.Bios = "default"
	}
	if m.Append == "" {
		m.Append = "console=0"
	}
	if m.Binary == "" {
		m.Binary = "qemu-system-riscv64"
	}
	if m.Name == "" {
		m.Name = "qemu"
	}
	return m
}

func (m Machine) base() []string {
	return []string{"-M", m.Board, "-smp", strconv.Itoa(m.SMP), "-m", m.Mem, "-cpu", m.CPU}
}

func (m Machine) file(ext string) string { return filepath.Join(m.Dir, m.Name+ext) }

// Cmdline is the command that Start runs, with the files it needs made.
func (m Machine) Cmdline(ctx context.Context) ([]string, error) {
	m = m.withDefaults()
	args := append(m.base(), "-bios", m.Bios, "-nodefaults", "-nographic", "-monitor", "none", "-serial", "stdio")
	if m.DTS != nil {
		dtb, err := m.deviceTree(ctx)
		if err != nil {
			return nil, err
		}
		args = append(args, "-dtb", dtb)
	}
	args = append(args, m.Args...)
	kernel := m.Kernel
	if m.LoadAt != 0 {
		b, err := os.ReadFile(m.Kernel)
		if err != nil {
			return nil, err
		}
		if err := m.needDir(); err != nil {
			return nil, err
		}
		kernel = m.file(".elf")
		if err := os.WriteFile(kernel, wrapELF(b, m.LoadAt), 0644); err != nil {
			return nil, err
		}
	}
	args = append(args, "-kernel", kernel, "-append", m.Append)
	return append([]string{m.Binary}, args...), nil
}

func (m Machine) needDir() error {
	if m.Dir == "" {
		return fmt.Errorf("qemu: no Dir for the files of %s", m.Name)
	}
	return os.MkdirAll(m.Dir, 0755)
}

// deviceTree dumps the machine's own device tree, edits its source and
// compiles it; it returns the file.
func (m Machine) deviceTree(ctx context.Context) (string, error) {
	if err := m.needDir(); err != nil {
		return "", err
	}
	base := m.file(".base.dtb")
	args := append(m.base(), m.Args...)
	args = append(args, "-display", "none", "-machine", "dumpdtb="+base)
	if out, err := exec.CommandContext(ctx, m.Binary, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s: dump the device tree: %v: %s", m.Binary, err, bytes.TrimSpace(out))
	}
	src, err := dtc(ctx, nil, "-I", "dtb", "-O", "dts", base)
	if err != nil {
		return "", err
	}
	d := &DTS{text: string(src)}
	m.DTS(d)
	if err := d.Err(); err != nil {
		return "", err
	}
	if err := os.WriteFile(m.file(".dts"), []byte(d.text), 0644); err != nil {
		return "", err
	}
	if _, err := dtc(ctx, []byte(d.text), "-I", "dts", "-O", "dtb", "-o", m.file(".dtb")); err != nil {
		return "", err
	}
	return m.file(".dtb"), nil
}

func dtc(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "dtc", append([]string{"-q"}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("dtc: %v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, nil
}

// A VM is a running machine.  Its Session is the console.
type VM struct {
	*expect.Session
	Cmd     []string
	cmd     *exec.Cmd
	stderr  *tail
	console *tail
	in      *os.File
	out     *os.File
	done    chan struct{}
}

// Start boots m.  The machine is killed when ctx is done or on Close.
func (m Machine) Start(ctx context.Context) (*VM, error) {
	argv, err := m.Cmdline(ctx)
	if err != nil {
		return nil, err
	}
	return start(ctx, argv, m.Log)
}

// start runs argv, whose console is on its standard input and output,
// and copies what the console prints to log if it is not nil.
func start(ctx context.Context, argv []string, log io.Writer) (*VM, error) {
	// The console is plain pipes: with -serial stdio qemu takes the
	// bytes as they come.
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	v := &VM{Cmd: argv, stderr: &tail{max: 64 << 10}, console: &tail{max: 64 << 10}, in: inW, out: outR, done: make(chan struct{})}
	v.cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
	v.cmd.Stdin, v.cmd.Stdout, v.cmd.Stderr = inR, outW, v.stderr
	v.cmd.SysProcAttr = procattr()
	err = v.cmd.Start()
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, err
	}
	go func() {
		v.cmd.Wait()
		close(v.done)
	}()
	v.Session = expect.New(outR, inW)
	v.Log = v.console
	if log != nil {
		v.Log = io.MultiWriter(v.console, log)
	}
	return v, nil
}

// Console is what the console printed, the end of it.
func (v *VM) Console() string { return v.console.String() }

// Stderr is what qemu said on its own account, the end of it.
func (v *VM) Stderr() string { return v.stderr.String() }

// Close kills the machine and waits for it.
func (v *VM) Close() {
	v.Session.Close()
	v.cmd.Process.Kill()
	<-v.done
	v.in.Close()
	v.out.Close()
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.TrimSpace(t.b))
}
