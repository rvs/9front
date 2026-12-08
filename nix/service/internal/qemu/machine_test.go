package qemu

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

var riscv = Machine{
	Arch:       "riscv64",
	Kernel:     "/k/9rva20",
	Mem:        "1G",
	BootArgs:   []string{"console=0"},
	NoDefaults: true,
}

func TestMachineOptions(t *testing.T) {
	m := riscv
	m.Board, m.CPU, m.SMP = "virt,aia=aplic-imsic", "rv64", "4"
	m.DTB = []byte("dtb")
	m.LoadAddr = 0x80200000
	m.Extra = w("-device virtio-rng-device")
	p, err := m.Plan(Host{OS: "linux", Arch: "amd64"}, nil, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := cat(w("-m 1G -smp 4 -display none -monitor none -serial stdio -no-reboot"),
		[]string{"-kernel", "/work/kernel.elf", "-append", "console=0"},
		w("-accel tcg -M virt,aia=aplic-imsic -cpu rv64 -bios default -nic none -dtb /work/machine.dtb -nodefaults -device virtio-rng-device"))
	if !reflect.DeepEqual(p.Args, want) {
		t.Errorf("args:\n got %q\nwant %q", p.Args, want)
	}
	if !reflect.DeepEqual(p.Files, map[string][]byte{"/work/machine.dtb": []byte("dtb")}) {
		t.Errorf("files %q", p.Files)
	}
	if want := (&ELF{Kernel: "/k/9rva20", Path: "/work/kernel.elf", Addr: 0x80200000}); !reflect.DeepEqual(p.ELF, want) {
		t.Errorf("elf %+v, want %+v", p.ELF, want)
	}
}

func TestMachineDefaults(t *testing.T) {
	p, err := Machine{Arch: "amd64", Kernel: "/k/9pc64"}.Plan(Host{}, nil, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := cat(head("stdio"), []string{"-kernel", "/k/9pc64", "-append", ""}, w("-accel tcg -nic none"))
	if !reflect.DeepEqual(p.Args, want) || len(p.Files) != 0 || p.ELF != nil {
		t.Errorf("plan %q %q %v, want args %q", p.Args, p.Files, p.ELF, want)
	}
}

func TestMachineErrors(t *testing.T) {
	for _, tt := range []struct {
		m    Machine
		want string
	}{
		{Machine{Arch: "mips"}, `qemu: no architecture "mips"`},
		{Machine{Arch: "arm64", Display: VGA}, "qemu: VGA is for x86 kernels"},
		{Machine{Arch: "riscv64", Display: KittyUART}, "qemu: Kitty on a UART needs an x86 COM2"},
		{Machine{Arch: "amd64", LoadAddr: 1}, "qemu: a load address is for riscv64 kernels"},
		{Machine{Arch: "386", DTB: []byte{}}, "qemu: x86 has no device tree"},
		{Machine{Arch: "amd64", Display: Kitty, KittyScale: 9}, "qemu: the Kitty scale is 0 to 8"},
		{Machine{Arch: "arm64", Mem: "lots"}, "qemu: memory must be a size such as 512M, not lots"},
	} {
		if _, err := tt.m.Plan(Host{}, nil, "/work"); err == nil || err.Error() != tt.want {
			t.Errorf("%+v: %v, want %q", tt.m, err, tt.want)
		}
	}
}

// The ELF is what the CI's qemutest.sh makes with Python: one
// loadable segment at the address, the kernel 4 KiB into the file.
func TestWrapELF(t *testing.T) {
	kernel := []byte("kernel bytes")
	e := WrapELF(kernel, 0x80200000)
	if len(e) != 0x1000+len(kernel) || !bytes.Equal(e[0x1000:], kernel) {
		t.Fatalf("%d bytes", len(e))
	}
	le := binary.LittleEndian
	if string(e[:7]) != "\x7fELF\x02\x01\x01" || le.Uint16(e[16:]) != 2 || le.Uint16(e[18:]) != 243 ||
		le.Uint64(e[24:]) != 0x80200000 || le.Uint64(e[32:]) != 64 || le.Uint16(e[56:]) != 1 {
		t.Errorf("header % x", e[:64])
	}
	ph := e[64:]
	if le.Uint32(ph) != 1 || le.Uint32(ph[4:]) != 7 || le.Uint64(ph[8:]) != 0x1000 ||
		le.Uint64(ph[16:]) != 0x80200000 || le.Uint64(ph[24:]) != 0x80200000 ||
		le.Uint64(ph[32:]) != uint64(len(kernel)) || le.Uint64(ph[40:]) != uint64(len(kernel)) {
		t.Errorf("program header % x", ph[:56])
	}

	// Byte for byte the CI's, when Python is there to ask.
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	k := t.TempDir() + "/k"
	if err := os.WriteFile(k, kernel, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-", "0x80200000", k)
	cmd.Stdin = strings.NewReader(`import struct, sys
a = int(sys.argv[1], 0)
b = open(sys.argv[2], "rb").read()
h = b"\x7fELF\2\1\1" + bytes(9) + struct.pack("<HHIQQQIHHHHHH", 2, 243, 1, a, 64, 0, 0, 64, 56, 1, 0, 0, 0)
h += struct.pack("<IIQQQQQQ", 1, 7, 0x1000, a, a, len(b), len(b), 0x1000)
sys.stdout.buffer.write(h.ljust(0x1000, b"\0") + b)
`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, e) {
		t.Errorf("not the CI's ELF")
	}
}
