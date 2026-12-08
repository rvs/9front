// Package uimage reads and writes U-Boot legacy script images, the
// format of boot.scr and of the per-job ci.scr that the board sources.
package uimage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"time"
)

const (
	magic      = 0x27051956
	headerSize = 64
	nameSize   = 32

	OSLinux    = 5
	ArchRISCV  = 26
	TypeScript = 6
)

// Image is a decoded single-part script image.
type Image struct {
	Name string
	Time time.Time
	OS   byte
	Arch byte
	Text string
}

// Script encodes text as mkimage -A riscv -O linux -T script -C none would.
func Script(text, name string, t time.Time) []byte {
	be := binary.BigEndian
	data := make([]byte, 8+len(text))
	be.PutUint32(data[0:], uint32(len(text)))
	copy(data[8:], text)

	b := make([]byte, headerSize, headerSize+len(data))
	be.PutUint32(b[0:], magic)
	be.PutUint32(b[8:], uint32(t.Unix()))
	be.PutUint32(b[12:], uint32(len(data)))
	be.PutUint32(b[24:], crc32.ChecksumIEEE(data))
	b[28], b[29], b[30], b[31] = OSLinux, ArchRISCV, TypeScript, 0
	copy(b[32:32+nameSize-1], name)
	be.PutUint32(b[4:], crc32.ChecksumIEEE(b))
	return append(b, data...)
}

// ParseScript decodes and verifies a single-part script image.
func ParseScript(b []byte) (*Image, error) {
	be := binary.BigEndian
	if len(b) < headerSize+8 {
		return nil, errors.New("uimage: too short")
	}
	if be.Uint32(b) != magic {
		return nil, errors.New("uimage: bad magic")
	}
	h := append([]byte(nil), b[:headerSize]...)
	copy(h[4:8], []byte{0, 0, 0, 0})
	if crc32.ChecksumIEEE(h) != be.Uint32(b[4:]) {
		return nil, errors.New("uimage: bad header CRC")
	}
	size := int(be.Uint32(b[12:]))
	if size > len(b)-headerSize {
		return nil, fmt.Errorf("uimage: data size %d exceeds image", size)
	}
	data := b[headerSize : headerSize+size]
	if crc32.ChecksumIEEE(data) != be.Uint32(b[24:]) {
		return nil, errors.New("uimage: bad data CRC")
	}
	if b[30] != TypeScript || b[31] != 0 {
		return nil, fmt.Errorf("uimage: type %d comp %d is not an uncompressed script", b[30], b[31])
	}
	if len(data) < 8 || be.Uint32(data[4:]) != 0 {
		return nil, errors.New("uimage: not a single-part script")
	}
	n := int(be.Uint32(data))
	if n > len(data)-8 {
		return nil, errors.New("uimage: script length exceeds data")
	}
	return &Image{
		Name: string(bytes.TrimRight(b[32:32+nameSize], "\x00")),
		Time: time.Unix(int64(be.Uint32(b[8:])), 0).UTC(),
		OS:   b[28],
		Arch: b[29],
		Text: string(data[8 : 8+n]),
	}, nil
}
