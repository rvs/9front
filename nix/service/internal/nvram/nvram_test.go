package nvram

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The CI's .github/ci/cpu.nvram in aifoundry-org/9front (et, since
// b22728b3), made by 9front's auth/wrkey.
const ciSHA256 = "2e200306ae4f83e16314eca7f68122e8c3ed289fe07c2de32cad550dd98c5c13"

func TestCIIsTheCommittedFile(t *testing.T) {
	b, err := CI.Sector()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 512 {
		t.Fatalf("%d bytes", len(b))
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != ciSHA256 {
		t.Errorf("sha256 %x, want %s\n%x", sum, ciSHA256, b[:Size])
	}
}

func TestLayout(t *testing.T) {
	b, err := Safe{AuthID: "bootes", AuthDom: "example.com", Password: "secret", SecstoreKey: "ss"}.Sector()
	if err != nil {
		t.Fatal(err)
	}
	field := func(off, n int) string { return strings.TrimRight(string(b[off:off+n]), "\x00") }
	if got := field(31, 28); got != "bootes" {
		t.Errorf("authid %q", got)
	}
	if got := field(60, 48); got != "example.com" {
		t.Errorf("authdom %q", got)
	}
	if got := field(16, 14); got != "ss" {
		t.Errorf("secstore key %q", got)
	}
	// Each field's sum is 9 plus its bytes.
	for _, f := range []struct{ off, n int }{{0, 7}, {16, 14}, {31, 28}, {60, 48}, {109, 16}} {
		sum := byte(9)
		for _, c := range b[f.off : f.off+f.n] {
			sum += c
		}
		if b[f.off+f.n] != sum {
			t.Errorf("sum of field at %d: %#x, want %#x", f.off, b[f.off+f.n], sum)
		}
	}
	// No DES key: p9sk1 stays off, as wrkey's default.
	for _, c := range b[0:7] {
		if c != 0 {
			t.Errorf("DES key %x", b[0:7])
			break
		}
	}
	for _, c := range b[Size:] {
		if c != 0 {
			t.Error("bytes after the record are not zero")
			break
		}
	}
}

func TestLimits(t *testing.T) {
	for _, s := range []Safe{
		{AuthID: "", AuthDom: "front", Password: "p"},
		{AuthID: "glenda", AuthDom: "", Password: "p"},
		{AuthID: strings.Repeat("a", 28), AuthDom: "front", Password: "p"},
		{AuthID: "glenda", AuthDom: strings.Repeat("d", 48), Password: "p"},
		{AuthID: "glenda", AuthDom: "front", Password: "p", SecstoreKey: strings.Repeat("k", 14)},
		{AuthID: "glenda", AuthDom: "front", Password: strings.Repeat("p", 28)},
	} {
		if _, err := s.Sector(); err == nil {
			t.Errorf("%+v: no error", s)
		}
	}
}
