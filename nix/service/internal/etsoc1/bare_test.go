package etsoc1

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"strings"
	"testing"
)

// A seg is a PT_LOAD of an ELF image made by makeELF.
type seg struct {
	off   uint64 // in the file
	addr  uint64
	data  []byte // the file's part of it
	memsz uint64
}

// makeELF makes the file of an ELF64 RISC-V executable, whose program
// headers follow the ELF header and whose segments are where they say.
// The headers are written last, so that a segment can begin with them.
func makeELF(entry uint64, segs ...seg) []byte {
	h := elf.Header64{
		Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_RISCV), Version: 1, Entry: entry,
		Phoff: 64, Ehsize: 64, Phentsize: 56, Phnum: uint16(len(segs)),
	}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	var hdrs bytes.Buffer
	binary.Write(&hdrs, binary.LittleEndian, h)
	var img []byte
	for _, s := range segs {
		binary.Write(&hdrs, binary.LittleEndian, elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_X),
			Off: s.off, Vaddr: s.addr, Paddr: s.addr, Filesz: uint64(len(s.data)), Memsz: s.memsz, Align: 0x1000})
		if n := s.off + uint64(len(s.data)); n > uint64(len(img)) {
			img = append(img, make([]byte, n-uint64(len(img)))...)
		}
		copy(img[s.off:], s.data)
	}
	if n := hdrs.Len(); n > len(img) {
		img = append(img, make([]byte, n-len(img))...)
	}
	copy(img, hdrs.Bytes())
	return img
}

// leadELF makes the memory image of an ELF executable that has a bss:
// one segment, from the start of the file, which begins with its headers.
func leadELF(base, entry uint64, code []byte, bss uint64) []byte {
	data := append(make([]byte, 64+56), code...)
	return makeELF(entry, seg{addr: base, data: data, memsz: uint64(len(data)) + bss})
}

func TestFlattenLaysSegmentsOutByAddress(t *testing.T) {
	text := []byte("text text text")
	data := []byte("data")
	// the file's offsets are not the memory's offsets
	img := makeELF(0x800800f010,
		seg{off: 0x100, addr: 0x800800f000, data: text, memsz: uint64(len(text))},
		seg{off: 0x300, addr: 0x8008011000, data: data, memsz: 0x2000})
	b, err := Flatten(img)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != 0x800800f000 || b.Entry != 0x800800f010 || len(b.Image) != 0x4000 {
		t.Fatalf("base %#x, entry %#x, %#x bytes", b.Base, b.Entry, len(b.Image))
	}
	want := make([]byte, len(b.Image))
	copy(want, text)
	copy(want[0x2000:], data)
	if !bytes.Equal(b.Image, want) {
		t.Errorf("the image is not the segments at their addresses, the bss zero")
	}
	// the segments need not come lowest first
	img = makeELF(0x8008011000,
		seg{off: 0x300, addr: 0x8008011000, data: data, memsz: 0x2000},
		seg{off: 0x100, addr: 0x800800f000, data: text, memsz: uint64(len(text))})
	if b2, err := Flatten(img); err != nil || b2.Base != b.Base || b2.Entry != 0x8008011000 || !bytes.Equal(b2.Image, b.Image) {
		t.Errorf("segments out of order: %v", err)
	}
}

func TestFlattenOfAMemoryImageIsItself(t *testing.T) {
	code := []byte("code that is long enough to matter")
	img := leadELF(0x800800f000, 0x800800f080, code, 0)
	b, err := Flatten(img)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != 0x800800f000 || b.Entry != 0x800800f080 || !bytes.Equal(b.Image, img) {
		t.Errorf("base %#x, entry %#x, %d bytes for %d", b.Base, b.Entry, len(b.Image), len(img))
	}
	// and a bss makes it longer, by zeros
	b, err = Flatten(leadELF(0x800800f000, 0x800800f080, code, 0x1000))
	if err != nil || len(b.Image) != len(img)+0x1000 || !bytes.Equal(b.Image[120:len(img)], code) ||
		!bytes.Equal(b.Image[len(img):], make([]byte, 0x1000)) {
		t.Errorf("with a bss: %d bytes, %v", len(b.Image), err)
	}
}

func TestFlattenRefusesWhatIsNotAnImageOfTheMaxion(t *testing.T) {
	ok := seg{off: 0x100, addr: 0x800800f000, data: []byte("code"), memsz: 4}
	img := func(f func(h []byte, p []byte)) []byte {
		b := makeELF(0x800800f000, ok)
		f(b[:64], b[64:120])
		return b
	}
	for _, tc := range []struct {
		name string
		img  []byte
		want string
	}{
		{"empty", nil, "ELF header"},
		{"short", []byte("\x7fELF"), "ELF header"},
		{"text", []byte(strings.Repeat("not an ELF image ", 10)), "not 64-bit little-endian RISC-V"},
		{"32-bit", img(func(h, p []byte) { h[elf.EI_CLASS] = byte(elf.ELFCLASS32) }), "not 64-bit little-endian RISC-V"},
		{"big-endian", img(func(h, p []byte) { h[elf.EI_DATA] = byte(elf.ELFDATA2MSB) }), "not 64-bit little-endian RISC-V"},
		{"x86", img(func(h, p []byte) { binary.LittleEndian.PutUint16(h[18:], uint16(elf.EM_X86_64)) }), "not 64-bit little-endian RISC-V"},
		{"phentsize", img(func(h, p []byte) { binary.LittleEndian.PutUint16(h[54:], 32) }), "program headers"},
		{"phoff past the file", img(func(h, p []byte) { binary.LittleEndian.PutUint64(h[32:], 1<<40) }), "program headers"},
		{"phnum past the file", img(func(h, p []byte) { binary.LittleEndian.PutUint16(h[56:], 9999) }), "program headers"},
		{"nothing to load", img(func(h, p []byte) { binary.LittleEndian.PutUint32(p, uint32(elf.PT_NOTE)) }), "nothing to load"},
		{"empty segment", img(func(h, p []byte) { binary.LittleEndian.PutUint64(p[40:], 0) }), "nothing to load"},
		{"entry below", img(func(h, p []byte) { binary.LittleEndian.PutUint64(h[24:], 0x800800efff) }), "entry 0x800800efff is not in 0x800800f000 to 0x800800f004"},
		{"entry above", img(func(h, p []byte) { binary.LittleEndian.PutUint64(h[24:], 0x800800f004) }), "entry 0x800800f004 is not in"},
		{"segment past the file", img(func(h, p []byte) {
			binary.LittleEndian.PutUint64(p[32:], 1<<20)
			binary.LittleEndian.PutUint64(p[40:], 1<<20)
		}), "segment at 0x800800f000 is not in the file"},
		{"offset past the file", img(func(h, p []byte) { binary.LittleEndian.PutUint64(p[8:], 1<<40) }), "segment at 0x800800f000 is not in the file"},
		{"more file than memory", img(func(h, p []byte) { binary.LittleEndian.PutUint64(p[40:], 2) }), "segment at 0x800800f000 is malformed"},
		{"wrapping address", img(func(h, p []byte) { binary.LittleEndian.PutUint64(p[24:], ^uint64(0)-1) }), "segment at 0xfffffffffffffffe is malformed"},
		{"too big", img(func(h, p []byte) { binary.LittleEndian.PutUint64(p[40:], MaxBare+1) }), "more than"},
		{"in the firmware's", img(func(h, p []byte) {
			binary.LittleEndian.PutUint64(h[24:], FirmwareAddr)
			binary.LittleEndian.PutUint64(p[24:], FirmwareAddr)
		}), "not in the card's free DRAM"},
		{"past the DRAM", img(func(h, p []byte) {
			binary.LittleEndian.PutUint64(h[24:], BareHigh-2)
			binary.LittleEndian.PutUint64(p[24:], BareHigh-2)
		}), "not in the card's free DRAM"},
	} {
		if _, err := Flatten(tc.img); err == nil || !strings.HasPrefix(err.Error(), "etsoc1: ") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestIsELF(t *testing.T) {
	for _, tc := range []struct {
		kernel string
		want   bool
	}{
		{"\x7fELF\x02\x01\x01", true},
		{"\x7fELF", true},
		{"\x7fEL", false},
		{"", false},
		{"\xef\x00\x00\x04", false}, // 9maxion begins with a jump
		{" \x7fELF", false},
	} {
		if got := IsELF([]byte(tc.kernel)); got != tc.want {
			t.Errorf("IsELF(%q) = %v", tc.kernel, got)
		}
	}
}

func TestBareStagingIsOneFileAtItsBase(t *testing.T) {
	b := &Bare{Base: 0x800800f000, Entry: 0x80080709b0, Image: []byte("image")}
	st := b.staging(0)
	if len(st.names) != 1 || st.names[0] != "kernel" || string(st.files["kernel"]) != "image" || len(st.files) != 1 {
		t.Errorf("files %v %v", st.names, st.files)
	}
	if want := "kernel@0x800800f000 --entry 0x80080709b0 --harts 0xf --settle 2000"; st.args != want {
		t.Errorf("args %q, want %q", st.args, want)
	}
	if st := b.staging(1); !strings.Contains(st.args, " --harts 0x1 ") {
		t.Errorf("one hart: %q", st.args)
	}
	if st := b.staging(3); !strings.Contains(st.args, " --harts 0x7 ") {
		t.Errorf("three harts: %q", st.args)
	}
}
