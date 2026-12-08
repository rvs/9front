package qemu

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// With BVF_FAKE_QEMU set, the test binary plays QEMU: a probe succeeds
// if the variable says ok, hangs if it says hang, and a boot prints
// its arguments.
func TestMain(m *testing.M) {
	switch os.Getenv("BVF_FAKE_QEMU") {
	case "":
		os.Exit(m.Run())
	case "hang":
		time.Sleep(time.Hour)
	case "ok":
		b, _ := io.ReadAll(os.Stdin)
		if string(b) != "{\"execute\":\"qmp_capabilities\"}\n{\"execute\":\"quit\"}\n" {
			os.Exit(2)
		}
		os.Exit(0)
	case "boot":
		os.Stdout.WriteString(os.Args[len(os.Args)-1])
		os.Exit(0)
	}
	os.Exit(1)
}

func TestQMPProbe(t *testing.T) {
	defer func(d time.Duration) { ProbeTimeout = d }(ProbeTimeout)
	ProbeTimeout = 300 * time.Millisecond
	for fake, want := range map[string]bool{"ok": true, "fail": false, "hang": false} {
		t.Setenv("BVF_FAKE_QEMU", fake)
		start := time.Now()
		if got := QMPProbe(os.Args[0], nil); got != want {
			t.Errorf("%s: %v", fake, got)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: %v", fake, d)
		}
	}
	if QMPProbe(filepath.Join(t.TempDir(), "missing"), nil) {
		t.Error("a missing QEMU worked")
	}
}

func TestPrepareAndRun(t *testing.T) {
	dir := t.TempDir()
	kernel := filepath.Join(dir, "9rva20")
	if err := os.WriteFile(kernel, []byte("kernel"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := riscv
	m.Kernel, m.LoadAddr, m.DTB = kernel, 0x90200000, []byte("dtb")
	work := filepath.Join(dir, "work")
	p, err := m.Plan(Host{}, nil, work)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Prepare(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{
		filepath.Join(work, "machine.dtb"): []byte("dtb"),
		filepath.Join(work, "kernel.elf"):  WrapELF([]byte("kernel"), 0x90200000),
	} {
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, want) {
			t.Errorf("%s: %q %v", path, b, err)
		}
	}

	p.Qemu = os.Args[0]
	t.Setenv("BVF_FAKE_QEMU", "boot")
	out, err := p.Command(context.Background()).Output()
	if err != nil || string(out) != "-nodefaults" {
		t.Errorf("ran: %q %v", out, err)
	}

	m.Kernel = filepath.Join(dir, "missing")
	p, _ = m.Plan(Host{}, nil, work)
	if err := p.Prepare(); err == nil {
		t.Error("prepared a missing kernel")
	}
}
