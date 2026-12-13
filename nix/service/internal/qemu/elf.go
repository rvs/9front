package qemu

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
)

// wrapELF makes an ELF executable of a raw kernel: QEMU loads a raw
// kernel at its own address but an ELF where its program header says.
func wrapELF(kernel []byte, addr uint64) []byte {
	n := uint64(len(kernel))
	h := elf.Header64{
		Ident:     [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
		Type:      uint16(elf.ET_EXEC),
		Machine:   uint16(elf.EM_RISCV),
		Version:   uint32(elf.EV_CURRENT),
		Entry:     addr,
		Phoff:     64,
		Ehsize:    64,
		Phentsize: 56,
		Phnum:     1,
	}
	p := elf.Prog64{
		Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_W | elf.PF_X),
		Off: 0x1000, Vaddr: addr, Paddr: addr, Filesz: n, Memsz: n, Align: 0x1000,
	}
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h)
	binary.Write(&b, binary.LittleEndian, p)
	b.Write(make([]byte, 0x1000-b.Len()))
	b.Write(kernel)
	return b.Bytes()
}
