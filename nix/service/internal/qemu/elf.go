package qemu

import "encoding/binary"

// WrapELF puts a raw RISC-V kernel in an ELF whose one segment QEMU
// loads at addr, as the CI's qemutest.sh does for LOADADDR: QEMU loads
// raw images only 2 MiB into RAM.
func WrapELF(kernel []byte, addr uint64) []byte {
	const off = 0x1000
	e := make([]byte, off, off+len(kernel))
	le := binary.LittleEndian
	copy(e, "\x7fELF\x02\x01\x01") // 64-bit, little-endian, version 1
	le.PutUint16(e[16:], 2)        // executable
	le.PutUint16(e[18:], 243)      // RISC-V
	le.PutUint32(e[20:], 1)
	le.PutUint64(e[24:], addr) // entry
	le.PutUint64(e[32:], 64)   // program headers
	le.PutUint16(e[52:], 64)   // header size
	le.PutUint16(e[54:], 56)   // program header size
	le.PutUint16(e[56:], 1)    // one of them
	ph := e[64:]
	le.PutUint32(ph, 1)     // loadable
	le.PutUint32(ph[4:], 7) // rwx
	le.PutUint64(ph[8:], off)
	le.PutUint64(ph[16:], addr)
	le.PutUint64(ph[24:], addr)
	le.PutUint64(ph[32:], uint64(len(kernel)))
	le.PutUint64(ph[40:], uint64(len(kernel)))
	le.PutUint64(ph[48:], off)
	return append(e, kernel...)
}
