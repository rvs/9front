package qemu

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fake writes a qemu that dumps a device tree, when asked to, from
// $BASEDTB and is otherwise a console that echoes what it is typed.
func fake(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "qemu-fake")
	script := `#!/bin/sh
for a; do
	case $a in
	dumpdtb=*) cp "$BASEDTB" "${a#dumpdtb=}"; exit 0 ;;
	esac
done
echo "args: $*" >&2
echo "bootargs is"
while read l; do echo "got $l"; done
`
	if err := os.WriteFile(p, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

// hasPair reports whether argv has the option a with the value b.
func hasPair(argv []string, a, b string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == a && argv[i+1] == b {
			return true
		}
	}
	return false
}

func TestStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var log bytes.Buffer
	m := Machine{Binary: fake(t), Kernel: "k", Mem: "2G", SMP: 4, Append: "console=0 *x=1", Log: &log}
	v, err := m.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.Timeout = 10 * time.Second
	if _, err := v.Want("bootargs is"); err != nil {
		t.Fatal(err)
	}
	if err := v.Send("hello\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Want("got hello"); err != nil {
		t.Fatal(err)
	}
	for _, w := range [][]string{{"-M", "virt"}, {"-smp", "4"}, {"-m", "2G"}, {"-bios", "default"}, {"-serial", "stdio"},
		{"-kernel", "k"}, {"-append", "console=0 *x=1"}} {
		if !hasPair(v.Cmd, w[0], w[1]) {
			t.Errorf("no %v in %q", w, v.Cmd)
		}
	}
	if !strings.Contains(v.Stderr(), "args: -M virt") {
		t.Errorf("stderr %q", v.Stderr())
	}
	if c := v.Console(); !strings.Contains(c, "bootargs is") || !strings.Contains(c, "got hello") {
		t.Errorf("console %q", c)
	}
	if !strings.Contains(log.String(), "got hello") {
		t.Errorf("log %q", log.String())
	}
}

func TestStartEOF(t *testing.T) {
	m := Machine{Binary: "false", Kernel: "k"}
	v, err := m.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := v.Want("x"); err == nil || !strings.Contains(err.Error(), "eof") {
		t.Errorf("err %v, want eof", err)
	}
}

func TestStartNoBinary(t *testing.T) {
	if _, err := (Machine{Binary: "/nonexistent/qemu"}).Start(context.Background()); err == nil {
		t.Error("started a missing binary")
	}
}

func TestDeviceTree(t *testing.T) {
	if _, err := exec.LookPath("dtc"); err != nil {
		t.Skip("no dtc")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "base.dts")
	base := filepath.Join(dir, "base.dtb")
	if err := os.WriteFile(src, []byte("/dts-v1/;\n/ {\n\tmodel = \"x\";\n};\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("dtc", "-q", "-I", "dts", "-O", "dtb", "-o", base, src).CombinedOutput(); err != nil {
		t.Fatalf("dtc: %v: %s", err, out)
	}
	t.Setenv("BASEDTB", base)

	ctx := context.Background()
	m := Machine{Binary: fake(t), Kernel: "k", Dir: filepath.Join(dir, "out"), Name: "t",
		DTS: func(d *DTS) {
			d.Replace(`"x"`, `"y"`)
			d.MemReserve(0x90000000, 0x1000)
			d.Add("\tchosen {\n\t};")
		}}
	argv, err := m.Cmdline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(argv, "-dtb"); i < 0 || argv[i+1] != filepath.Join(dir, "out", "t.dtb") {
		t.Fatalf("no -dtb in %q", argv)
	}
	b, err := os.ReadFile(filepath.Join(dir, "out", "t.dts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`model = "y"`, "/memreserve/ 0x90000000 0x1000;", "chosen {"} {
		if !strings.Contains(string(b), s) {
			t.Errorf("no %q in\n%s", s, b)
		}
	}
	back, err := dtc(ctx, nil, "-I", "dtb", "-O", "dts", filepath.Join(dir, "out", "t.dtb"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), `model = "y"`) {
		t.Errorf("the compiled tree lacks the edit:\n%s", back)
	}

	// an edit that matches nothing fails the start
	m.DTS = func(d *DTS) { d.Replace("nothing", "x") }
	if _, err := m.Cmdline(ctx); err == nil || !strings.Contains(err.Error(), "nothing") {
		t.Errorf("err %v", err)
	}
}

func TestLoadAt(t *testing.T) {
	dir := t.TempDir()
	k := filepath.Join(dir, "k")
	if err := os.WriteFile(k, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}
	argv, err := (Machine{Binary: "q", Kernel: k, LoadAt: 0x90200000, Dir: dir, Name: "t"}).Cmdline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(argv, "-kernel"); i < 0 || argv[i+1] != filepath.Join(dir, "t.elf") {
		t.Errorf("argv %q", argv)
	}
	if _, err := (Machine{Binary: "q", Kernel: k, LoadAt: 1}).Cmdline(context.Background()); err == nil {
		t.Error("no Dir for the ELF")
	}
}
