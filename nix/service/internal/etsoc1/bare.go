package etsoc1

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
)

// A Bare is an image that runs by itself on the Maxion cores, in M-mode,
// with no OpenSBI and no device tree: TamaGo's kotama, say.  It is an
// ELF executable, or the memory image of one, and its header says where
// it goes and where it starts.
type Bare struct {
	Base  uint64 // where it is loaded: its lowest segment
	Entry uint64 // where every hart starts
	Image []byte // the segments as they are in memory from Base, the bss zeroed
}

// MaxBare is the size of the largest image that a boot stages.
const MaxBare = 1 << 30

// Where an image alone may go: the card's 32 GiB of DRAM above the
// firmware's 128 MiB, which hold the Minion firmware, the PCIe DMA
// lists and the service processor's scratch.
const (
	BareLow  = 0x8008000000
	BareHigh = 0x8800000000
)

// IsELF says whether the kernel begins with an ELF header.  What OpenSBI
// jumps to begins with code, so a kernel that does is not that.
func IsELF(kernel []byte) bool {
	return bytes.HasPrefix(kernel, []byte(elf.ELFMAG))
}

// Flatten makes a Bare of an ELF64 RISC-V file, laying its loadable
// segments out at their physical addresses.  A file that is laid out so
// already, with each offset its address less Base, flattens to itself.
func Flatten(img []byte) (*Bare, error) {
	var h elf.Header64
	if err := binary.Read(bytes.NewReader(img), binary.LittleEndian, &h); err != nil {
		return nil, fmt.Errorf("etsoc1: ELF header: %w", err)
	}
	if !IsELF(img) || elf.Class(h.Ident[elf.EI_CLASS]) != elf.ELFCLASS64 ||
		elf.Data(h.Ident[elf.EI_DATA]) != elf.ELFDATA2LSB || elf.Machine(h.Machine) != elf.EM_RISCV {
		return nil, errors.New("etsoc1: the ELF image is not 64-bit little-endian RISC-V")
	}
	if int(h.Phentsize) != binary.Size(elf.Prog64{}) || h.Phoff > uint64(len(img)) {
		return nil, errors.New("etsoc1: the ELF image's program headers are not in it")
	}
	var segs []elf.Prog64
	for i := uint64(0); i < uint64(h.Phnum); i++ {
		var p elf.Prog64
		off := h.Phoff + i*uint64(h.Phentsize)
		if off > uint64(len(img)) || binary.Read(bytes.NewReader(img[off:]), binary.LittleEndian, &p) != nil {
			return nil, errors.New("etsoc1: the ELF image's program headers are not in it")
		}
		if elf.ProgType(p.Type) == elf.PT_LOAD && p.Memsz > 0 {
			segs = append(segs, p)
		}
	}
	if len(segs) == 0 {
		return nil, errors.New("etsoc1: the ELF image has nothing to load")
	}
	base, end := ^uint64(0), uint64(0)
	for _, p := range segs {
		if p.Paddr+p.Memsz < p.Paddr || p.Filesz > p.Memsz {
			return nil, fmt.Errorf("etsoc1: the ELF image's segment at %#x is malformed", p.Paddr)
		}
		if p.Off > uint64(len(img)) || p.Filesz > uint64(len(img))-p.Off {
			return nil, fmt.Errorf("etsoc1: the ELF image's segment at %#x is not in the file", p.Paddr)
		}
		base, end = min(base, p.Paddr), max(end, p.Paddr+p.Memsz)
	}
	if end-base > MaxBare {
		return nil, fmt.Errorf("etsoc1: the ELF image is %d bytes from %#x to %#x, more than %d", end-base, base, end, MaxBare)
	}
	if base < BareLow || end > BareHigh {
		return nil, fmt.Errorf("etsoc1: the ELF image is at %#x to %#x, not in the card's free DRAM, %#x to %#x", base, end, uint64(BareLow), uint64(BareHigh))
	}
	if h.Entry < base || h.Entry >= end {
		return nil, fmt.Errorf("etsoc1: the ELF image's entry %#x is not in %#x to %#x", h.Entry, base, end)
	}
	b := &Bare{Base: base, Entry: h.Entry, Image: make([]byte, end-base)}
	for _, p := range segs {
		copy(b.Image[p.Paddr-base:], img[p.Off:p.Off+p.Filesz])
	}
	return b, nil
}

// staging is the one file of a boot of the image, which et-maxion loads
// and starts on the first harts, all four if harts is 0.
func (b *Bare) staging(harts int) staging {
	mask := 0xf
	if harts > 0 {
		mask = 1<<harts - 1
	}
	return staging{
		names: []string{"kernel"},
		files: map[string][]byte{"kernel": b.Image},
		args:  fmt.Sprintf("kernel@%#x --entry %#x --harts %#x --settle 2000", b.Base, b.Entry, mask),
	}
}
