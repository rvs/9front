package qemutest

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/qemu"
)

// With BVF_FAKE_QEMU set, the test binary plays QEMU running a kernel
// that prints the variable's value, then a ramdisk shell that echoes
// commands and answers cat /dev/sysstat.
func TestMain(m *testing.M) {
	boot := os.Getenv("BVF_FAKE_QEMU")
	if boot == "" {
		os.Exit(m.Run())
	}
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	w.WriteString(strings.ReplaceAll(boot, `\n`, "\r\n"))
	w.Flush()
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\r')
		if err != nil {
			return
		}
		line = strings.TrimSuffix(line, "\r")
		w.WriteString(line + "\r\n")
		switch {
		case line == "!rc":
		case strings.HasPrefix(line, "cat /dev/sysstat;"):
			w.WriteString("          0  1 2\r\n          1  3 4\r\nEND\r\n")
		case strings.HasPrefix(line, "cat '#P/archctl';"):
			w.WriteString("soc virt riscv-virtio\r\nEND\r\n")
		case strings.HasPrefix(line, "sleep 2; echo slept;"):
			w.WriteString("slept\r\nEND\r\n")
		default:
			w.WriteString("END\r\n")
		}
		w.WriteString("% ")
		w.Flush()
	}
}

func fake(t *testing.T, boot string) (kernel, out string) {
	t.Helper()
	old := QEMU
	QEMU = os.Args[0]
	t.Cleanup(func() { QEMU = old })
	t.Setenv("BVF_FAKE_QEMU", boot)
	dir := t.TempDir()
	kernel = filepath.Join(dir, "9rva23")
	if err := os.WriteFile(kernel, []byte("kernel"), 0o644); err != nil {
		t.Fatal(err)
	}
	return kernel, filepath.Join(dir, "out")
}

func TestPass(t *testing.T) {
	kernel, out := fake(t, `l2init: no Zicbom; fences only, not DMA-safe\nbootargs is (tcp, local!device)[]\n`)
	r := Run(context.Background(), find(t, "rva20/smoke"), kernel, out)
	if r.Err != nil || r.Name != "rva20/smoke" {
		t.Fatalf("%+v", r)
	}
	log, err := os.ReadFile(filepath.Join(out, "rva20/smoke.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "% cat /dev/sysstat; echo E^ND\r\n") || !strings.HasSuffix(string(log), "\nPASS\n") {
		t.Errorf("log %q", log)
	}
}

func TestFail(t *testing.T) {
	defer func(d time.Duration) { WantTimeout = d }(WantTimeout)
	WantTimeout = 200 * time.Millisecond
	for _, tt := range []struct {
		test, boot, err string
	}{
		{"smp", `bootargs is\n`, `"cat /dev/sysstat" lacks "          3 "`},
		{"virt", `cpu0: panic: no plic\n`, `unexpected panic: no plic`},
		{"virt", `plic: 95 sources, context 1\nno bootargs\n`, `timeout waiting for "bootargs is"`},
		{"lowmem", `bank 0x80000000-0x88000000\nbank 0x88800000-0x90000000\n`, `"bank 0x80000000-" before "-0x90000000"`},
		{"nopci", `bootargs is\n`, `dumping the device tree`},
	} {
		kernel, out := fake(t, tt.boot)
		if tt.test == "nopci" {
			QEMU = filepath.Join(t.TempDir(), "missing")
		}
		r := Run(context.Background(), find(t, tt.test), kernel, out)
		if r.Err == nil || !strings.Contains(r.Err.Error(), tt.err) {
			t.Errorf("%s: %v, want %s", tt.test, r.Err, tt.err)
			continue
		}
		log, _ := os.ReadFile(filepath.Join(out, tt.test+".log"))
		if !strings.HasSuffix(string(log), "\nFAIL: "+r.Err.Error()+"\n") {
			t.Errorf("%s: log %q", tt.test, log)
		}
	}
}

func find(t *testing.T, name string) *Test {
	for _, x := range Tests {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("no test %s", name)
	return nil
}

func TestTests(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range Tests {
		if seen[x.Name] || x.Doc == "" || x.Script == nil {
			t.Errorf("%s: duplicate, or no doc or script", x.Name)
		}
		seen[x.Name] = true
		m := x.Machine("/k")
		if _, err := m.Plan(qemu.Host{}, nil, "/work"); err != nil {
			t.Errorf("%s: %v", x.Name, err)
		}
	}
}
