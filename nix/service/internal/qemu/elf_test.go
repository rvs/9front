package qemu

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"fmt"
	"testing"
)

func TestWrapELF(t *testing.T) {
	const addr = 0x8600200000
	k := make([]byte, 256)
	for i := range k {
		k[i] = byte(i)
	}
	b := wrapELF(k, addr)
	// the bytes that qemutest.sh's python made for the same kernel
	if got, want := fmt.Sprintf("%x", sha256.Sum256(b)), "f8b8c630e42f451537d86cf2ef830e6a880036451beef7c1b11dce89f18449d7"; got != want {
		t.Errorf("sha256 %s, want %s", got, want)
	}
	f, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if f.Machine != elf.EM_RISCV || f.Class != elf.ELFCLASS64 || f.Entry != addr || len(f.Progs) != 1 {
		t.Fatalf("header: %v %v %#x %d progs", f.Machine, f.Class, f.Entry, len(f.Progs))
	}
	p := f.Progs[0]
	data := make([]byte, p.Filesz)
	if _, err := p.ReadAt(data, 0); err != nil {
		t.Fatal(err)
	}
	if p.Type != elf.PT_LOAD || p.Paddr != addr || !bytes.Equal(data, k) {
		t.Errorf("program: %v at %#x, %d bytes", p.Type, p.Paddr, len(data))
	}
}
