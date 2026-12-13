package qtest

import "testing"

func TestQEMUVersion(t *testing.T) {
	for _, c := range []struct {
		out          string
		major, minor int
		ok           bool
	}{
		{"QEMU emulator version 8.2.2\nCopyright (c) 2003-2023 Fabrice Bellard\n", 8, 2, true},
		{"QEMU emulator version 6.2.0 (Debian 1:6.2+dfsg-2ubuntu6.32)\n", 6, 2, true},
		{"QEMU emulator version 10.0.0\n", 10, 0, true},
		{"QEMU emulator version 9\n", 0, 0, false},
		{"not qemu\n", 0, 0, false},
		{"", 0, 0, false},
	} {
		major, minor, ok := qemuVersion(c.out)
		if ok != c.ok || ok && (major != c.major || minor != c.minor) {
			t.Errorf("qemuVersion(%q) = %d, %d, %v; want %d, %d, %v", c.out, major, minor, ok, c.major, c.minor, c.ok)
		}
	}
}
