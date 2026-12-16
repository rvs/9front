package main

import (
	"bufio"
	"bytes"
	"debug/elf"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"nixy/internal/target"
)

func TestPrintListAligns(t *testing.T) {
	var b strings.Builder
	printList(&b, []target.Info{
		{Name: "bvf", Style: "uboot", Doc: "a board"},
		{Name: "qemu-riscv64", Style: "qemu", Doc: "QEMU of riscv64"},
	})
	want := "bvf           uboot  a board\n" +
		"qemu-riscv64  qemu   QEMU of riscv64\n"
	if got := b.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// fakeCard is an ET-SoC-1 card for nixy boot: ssh is sh here, et-maxion
// a script that marks the card booted, and the Maxion's console a pty
// whose kernel prints its boot and runs a shell that echoes each line.
func fakeCard(t *testing.T) (dir, console string) {
	dir = t.TempDir()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no ptys: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		t.Fatal(e)
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); e != 0 {
		t.Fatal(e)
	}
	files := map[string]string{
		"ssh":       "#!/bin/sh\neval \"cmd=\\${$#}\"\nexec sh -c \"$cmd\"\n",
		"et-maxion": "#!/bin/sh\ncase $1 in\nboot)\n\techo \"$*\" >" + dir + "/args\n\techo 'started entry=0x8004200000'\n\techo 'status=0 latency=1 us'\n\ttouch " + dir + "/booted ;;\nesac\n",
		"fw":        "FW",
		"dtb":       "DTB",
	}
	for f, s := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(dir, "booted")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		m.WriteString("OpenSBI v1.9\r\nbootargs is (tcp, tls, il, local!device)[]\r\n")
		in := bufio.NewReader(m)
		for {
			line, err := in.ReadString('\r')
			if err != nil {
				return
			}
			m.WriteString(strings.TrimSuffix(line, "\r") + "\r\n% ")
		}
	}()
	return dir, "/dev/pts/" + strconv.Itoa(int(n))
}

func TestBootRunsTheChecksOfTheConfiguredCard(t *testing.T) {
	dir, console := fakeCard(t)
	out := filepath.Join(dir, "out")
	raw := filepath.Join(dir, "raw")
	// the configuration's target, the default of -target
	cfg := filepath.Join(dir, "labs.json")
	if err := os.WriteFile(cfg, []byte(`{"target": "et", "targets": {"et": {"style": "etsoc1", "host": "root@card", "console": "`+console+`", "lock": ""}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runBoot([]string{"-config", cfg,
		"-set", "ssh=" + filepath.Join(dir, "ssh"), "-set", "firmware=" + filepath.Join(dir, "fw"), "-set", "dtb=" + filepath.Join(dir, "dtb"),
		"-set", `busy=["no-workload-` + strconv.Itoa(os.Getpid()) + `"]`, "-set", "type_delay=1us",
		"-set", "timeout=10s", "-set", "out=" + out,
		"-check", "basic", "-raw", raw, filepath.Join(dir, "fw")})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{raw, filepath.Join(out, "console.log")} {
		b, _ := os.ReadFile(f)
		if !strings.Contains(string(b), "bootargs is") || !strings.Contains(string(b), "[check boot: PASS]") {
			t.Errorf("%s: %q", f, b)
		}
	}
}

// elfImage is a program for the Maxion, as TamaGo builds one: the
// memory from base on, whose ELF header is the start of its one segment.
func elfImage(base, entry uint64) []byte {
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_RISCV), Version: 1, Entry: entry,
		Phoff: 64, Ehsize: 64, Phentsize: 56, Phnum: 1}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	img := make([]byte, 4096)
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h)
	binary.Write(&b, binary.LittleEndian, elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_X),
		Vaddr: base, Paddr: base, Filesz: uint64(len(img)), Memsz: uint64(len(img)), Align: 0x1000})
	copy(img, b.Bytes())
	return img
}

func TestBootRunsAnELFImageOnACardWithNoFirmware(t *testing.T) {
	dir, console := fakeCard(t)
	cfg := filepath.Join(dir, "labs.json")
	if err := os.WriteFile(cfg, []byte(`{"target": "et", "targets": {"et": {"style": "etsoc1", "host": "root@card", "console": "`+console+`", "lock": ""}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(dir, "kotama.bin")
	if err := os.WriteFile(kernel, elfImage(0x800800f000, 0x800800f9b0), 0o644); err != nil {
		t.Fatal(err)
	}
	common := []string{"-config", cfg, "-set", "ssh=" + filepath.Join(dir, "ssh"),
		"-set", `busy=["no-workload-` + strconv.Itoa(os.Getpid()) + `"]`, "-set", "type_delay=1us",
		"-set", "timeout=10s", "-set", "out=" + filepath.Join(dir, "out")}
	run := func(more ...string) error {
		return runBoot(append(append(append([]string{}, common...), more...), kernel))
	}
	// refused before the card is touched
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "pass marker"},
		{[]string{"-check", "basic"}, "-check and -bench are for 9front"},
		{[]string{"-set", `pass=["OpenSBI"]`, "-set", "dtb=" + filepath.Join(dir, "dtb")}, "dtb cannot be set"},
		{[]string{"-set", `pass=["OpenSBI"]`, "-set", "all=true", "-set", "boot_args=x"}, "all, boot_args cannot be set"},
	} {
		if err := run(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "booted")); err == nil {
		t.Fatal("booted the card")
	}
	if err := run("-set", `pass=["OpenSBI"]`, "-set", "harts=2"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if want := "boot kernel@0x800800f000 --entry 0x800800f9b0 --harts 0x3 --settle 2000\n"; string(args) != want {
		t.Errorf("et-maxion %q, want %q", args, want)
	}
}

func TestBootWantsATarget(t *testing.T) {
	err := runBoot([]string{"-config", filepath.Join(t.TempDir(), "none.json"), "k"})
	if err == nil || !strings.Contains(err.Error(), "-target") {
		t.Errorf("err = %v", err)
	}
}

func TestConfigPathIsTheUsersThenTheHosts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	if p := configPath(); p != "/etc/nixy/labs.json" {
		t.Errorf("without the user's: %s", p)
	}
	mine := filepath.Join(home, ".config", "nixy", "labs.json")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := configPath(); p != mine {
		t.Errorf("with the user's: %s", p)
	}
}

func TestConfigPrintsAKey(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "labs.json")
	if err := os.WriteFile(cfg, []byte(`{"target": "b", "targets": {"b": {"style": "uboot", "serial": "/dev/x",
		"board_host": "nixy@h", "power_unit": "p@%s.service", "root_addr": "192.168.7.1"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"target"}, "b\n"},
		{[]string{"state_dir"}, "/var/lib/nixy\n"},
		{[]string{"userland"}, "false\n"},
		{[]string{"-target", "b", "power_unit"}, "p@%s.service\n"},
		{[]string{"-target", "b", "root_addr"}, "192.168.7.1\n"},
		{[]string{"-target", "b", "baud"}, "115200\n"},
		{[]string{"-target", "b", "ssh_key"}, "/etc/nixy/board_ed25519\n"},
		{[]string{"-target", "b", "userland_boot_args"}, ""},
	} {
		got, err := capture(func() error { return runConfig(append([]string{"-config", cfg}, tc.args...)) })
		if err != nil || got != tc.want {
			t.Errorf("%v: %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}
	for _, args := range [][]string{{"nope"}, {"targets"}, {"-target", "b", "nope"}, {"-target", "c", "baud"}} {
		if _, err := capture(func() error { return runConfig(append([]string{"-config", cfg}, args...)) }); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

// capture is what f prints on the standard output.
func capture(f func() error) (string, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	old := os.Stdout
	os.Stdout = w
	err = f()
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b), err
}
