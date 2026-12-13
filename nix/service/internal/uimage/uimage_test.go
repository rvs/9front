package uimage

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseBoardScript(t *testing.T) {
	raw, err := os.ReadFile("testdata/board-boot.scr")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseScript(raw)
	if err != nil {
		t.Fatalf("ParseScript: %v", err)
	}
	if !strings.HasPrefix(s.Text, "# this assumes ${scriptaddr}") {
		t.Errorf("text starts %q", s.Text[:30])
	}
	if !strings.HasSuffix(s.Text, "bootm go;\n") {
		t.Errorf("text ends %q", s.Text[len(s.Text)-20:])
	}
	if s.Arch != ArchRISCV || s.OS != OSLinux {
		t.Errorf("arch/os = %d/%d", s.Arch, s.OS)
	}
	if s.Time != time.Unix(0x64efaab2, 0).UTC() {
		t.Errorf("time = %v", s.Time)
	}
}

func TestScriptRoundTripsBoardScript(t *testing.T) {
	raw, _ := os.ReadFile("testdata/board-boot.scr")
	s, err := ParseScript(raw)
	if err != nil {
		t.Fatal(err)
	}
	got := Script(s.Text, s.Name, s.Time)
	if !bytes.Equal(got, raw) {
		t.Fatalf("re-encoded script differs from mkimage's output\n got %x\nwant %x", got[:80], raw[:80])
	}
}

func TestScriptLayout(t *testing.T) {
	text := "echo hi\n"
	b := Script(text, "nixy ci", time.Unix(1700000000, 0))
	if len(b) != 64+8+len(text) {
		t.Fatalf("len = %d", len(b))
	}
	be := binary.BigEndian
	if be.Uint32(b[0:]) != 0x27051956 {
		t.Error("magic")
	}
	if be.Uint32(b[12:]) != uint32(8+len(text)) {
		t.Error("size")
	}
	if be.Uint32(b[24:]) != crc32.ChecksumIEEE(b[64:]) {
		t.Error("data crc")
	}
	h := append([]byte(nil), b[:64]...)
	copy(h[4:8], []byte{0, 0, 0, 0})
	if be.Uint32(b[4:]) != crc32.ChecksumIEEE(h) {
		t.Error("header crc")
	}
	if b[28] != OSLinux || b[29] != ArchRISCV || b[30] != TypeScript || b[31] != 0 {
		t.Errorf("os/arch/type/comp = %v", b[28:32])
	}
	if string(bytes.TrimRight(b[32:64], "\x00")) != "nixy ci" {
		t.Errorf("name = %q", b[32:64])
	}
	if be.Uint32(b[64:]) != uint32(len(text)) || be.Uint32(b[68:]) != 0 {
		t.Error("part list")
	}
	if string(b[72:]) != text {
		t.Error("text")
	}
}

func TestScriptTruncatesLongName(t *testing.T) {
	b := Script("x", strings.Repeat("n", 40), time.Unix(0, 0))
	if b[63] != 0 {
		t.Error("name must stay NUL terminated")
	}
	if _, err := ParseScript(b); err != nil {
		t.Error(err)
	}
}

func TestParseRejectsCorruption(t *testing.T) {
	good := Script("echo ok\n", "t", time.Unix(0, 0))
	cases := map[string]func([]byte) []byte{
		"short":      func(b []byte) []byte { return b[:40] },
		"magic":      func(b []byte) []byte { b[0] = 0; return b },
		"header crc": func(b []byte) []byte { b[40] = 'x'; return b },
		"data crc":   func(b []byte) []byte { b[len(b)-1] = 'X'; return b },
		"truncated":  func(b []byte) []byte { return b[:len(b)-2] },
		"not script": func(b []byte) []byte { b[30] = 2; return fixHCRC(b) },
		"compressed": func(b []byte) []byte { b[31] = 1; return fixHCRC(b) },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			b := mut(append([]byte(nil), good...))
			if _, err := ParseScript(b); err == nil {
				t.Error("accepted corrupt image")
			}
		})
	}
}

func fixHCRC(b []byte) []byte {
	copy(b[4:8], []byte{0, 0, 0, 0})
	binary.BigEndian.PutUint32(b[4:], crc32.ChecksumIEEE(b[:64]))
	return b
}
