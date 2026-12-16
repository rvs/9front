package target

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"nixy/internal/agent"
	"nixy/internal/board"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/console"
)

// load parses a configuration whose state directory is a temporary one;
// the stanzas are the body of "targets".
func load(t *testing.T, own, targets string) *config.Config {
	t.Helper()
	if own != "" {
		own += ","
	}
	cfg, err := config.ParseLocal([]byte(`{` + own + `"state_dir":"` + t.TempDir() + `/state","targets":{` + targets + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// openPTY returns the master side and the path of the slave side.
func openPTY(t *testing.T) (*os.File, string) {
	t.Helper()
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
	return m, "/dev/pts/" + strconv.Itoa(int(n))
}

func TestListHasTheStanzasByNameThenTheBuiltins(t *testing.T) {
	cfg := load(t, "", `"vm":{"style":"qemu","arch":"riscv64"},"et":{"style":"etsoc1"},"odd":{"style":"nonesuch"},"qemu-arm64":{"style":"qemu","arch":"arm64"}`)
	var got []string
	for _, i := range List(cfg) {
		got = append(got, i.Name+":"+i.Style)
		if i.Doc == "" {
			t.Errorf("%s has no doc", i.Name)
		}
	}
	// a stanza replaces a built-in target of its name
	if want := "et:etsoc1 odd:nonesuch qemu-arm64:qemu vm:qemu qemu-386:qemu qemu-amd64:qemu qemu-riscv64:qemu"; strings.Join(got, " ") != want {
		t.Errorf("list %v, want %s", got, want)
	}
}

func TestEveryStyleSaysWhatItIs(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Styles() {
		if s.Name == "" || s.Doc == "" || s.Parse == nil || s.Keys == nil || seen[s.Name] {
			t.Errorf("style %+v is not one", s)
		}
		seen[s.Name] = true
		if got, ok := style(s.Name); !ok || got.Name != s.Name {
			t.Errorf("style %q cannot be found", s.Name)
		}
	}
}

func TestOpenRefusesWhatItDoesNotKnow(t *testing.T) {
	cfg := load(t, "", `"vm":{"style":"qemu","arch":"riscv64"},"odd":{"style":"nonesuch"}`)
	for _, tc := range []struct{ name, want string }{
		{"nope", `no target "nope", only odd, vm, qemu-386, qemu-amd64, qemu-arm64, qemu-riscv64`},
		{"odd", `no style "nonesuch", only agent, etsoc1, qemu, uboot`},
	} {
		if _, err := Find(cfg, tc.name, nil, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.name, err, tc.want)
		}
	}
}

// fakeQEMU is a qemu that prints what the kernel would and then waits.
func fakeQEMU(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "qemu-fake")
	script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case $1 in -kernel) kernel=$2; shift ;; -append) append=$2; shift ;; esac; shift; done\n" + body
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestQEMUStanzaBootsAKernel(t *testing.T) {
	bin := fakeQEMU(t, `echo "kernel $(cat $kernel)"; echo "args $append"; printf '%% '; exec sleep 30`)
	cfg := load(t, "", `"vm":{"style":"qemu","arch":"riscv64","binary":"`+bin+`","accel":"tcg","root":"`+t.TempDir()+`","dir":"`+t.TempDir()+`","timeout":"20s","linger":"50ms","boot_args":"console=0 service=cpu"}`)
	tg, err := Find(cfg, "vm", nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if tg.Name != "vm" || tg.Style != "qemu" || tg.Lock != "" || !tg.Userland || tg.Script || !tg.BootArgs {
		t.Errorf("target %+v", tg)
	}
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt()
	r, err := runner.Run(t.Context(), boot.Job{Nonce: "n", Kernel: []byte("KERNEL")})
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for _, l := range r.Lines {
		text = append(text, l.Text)
	}
	if r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("verdict %v (%s): %v", r.Verdict, r.Reason, text)
	}
	if got := strings.Join(text, "|"); !strings.Contains(got, "kernel KERNEL|args console=0 service=cpu|") {
		t.Errorf("console %s", got)
	}
	r, err = runner.Run(t.Context(), boot.Job{Nonce: "n", Kernel: []byte("K"), BootArgs: "console=0 x=1"})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	if got := r.Lines[len(r.Lines)-2].Text; got != "args console=0 x=1" {
		t.Errorf("the job's command line did not replace the target's: %q", got)
	}
}

func TestQEMUStanzaIsStrict(t *testing.T) {
	for _, tc := range []struct{ stanza, want string }{
		{`"style":"qemu"`, "arch"},
		{`"style":"qemu","arch":"mips"`, "arch"},
		{`"style":"qemu","arch":"riscv64","mem":512`, "mem"},
		{`"style":"qemu","arch":"riscv64","cpus":2`, "cpus"},
		{`"style":"qemu","arch":"riscv64","timeout":"soon"`, "timeout"},
		{`"style":"qemu","arch":"riscv64","pass":["("]`, "pass"},
		{`"style":"qemu","arch":"riscv64","fail":["("]`, "fail"},
	} {
		cfg := load(t, "", `"vm":{`+tc.stanza+`}`)
		_, err := Find(cfg, "vm", nil, slog.New(slog.DiscardHandler))
		if err == nil || !strings.Contains(err.Error(), "targets.vm") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want targets.vm and %q", tc.stanza, err, tc.want)
		}
	}
}

func TestETSoC1Stanza(t *testing.T) {
	dir := t.TempDir()
	fw := filepath.Join(dir, "fw_jump.bin")
	if err := os.WriteFile(fw, []byte("FW"), 0o644); err != nil {
		t.Fatal(err)
	}
	const card = `"style":"etsoc1","host":"root@card","console":"/dev/null"`
	log := slog.New(slog.DiscardHandler)
	cfg := load(t, "", `"et":{`+card+`,"firmware":"`+fw+`","harts":2,"type_delay":"5ms","busy":["campaign"],"pass":["Plan 9"]}`)
	tg, err := Find(cfg, "et", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if tg.Style != "etsoc1" || tg.Userland || tg.Script || !tg.BootArgs || tg.Lock != filepath.Join(cfg.StateDir, "lock-et") {
		t.Errorf("target %+v", tg)
	}
	for _, tc := range []struct{ stanza, want string }{
		{`"style":"etsoc1","console":"/dev/null","firmware":"` + fw + `"`, "host is required"},
		{`"style":"etsoc1","host":"root@card","firmware":"` + fw + `"`, "console is required"},
		{card + `,"firmware":"` + fw + `","harts":9`, "harts"},
		{card + `,"firmware":"` + fw + `","cores":9`, "cores"},
		{card + `,"firmware":"` + fw + `","fail":["("]`, "fail"},
	} {
		cfg := load(t, "", `"et":{`+tc.stanza+`}`)
		_, err := Find(cfg, "et", nil, log)
		if err == nil || !strings.Contains(err.Error(), "targets.et") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want targets.et and %q", tc.stanza, err, tc.want)
		}
	}
	// the images are read when the card is opened
	for _, tc := range []struct{ stanza, want string }{
		{card + `,"firmware":"` + dir + `/nonesuch"`, "firmware"},
		{card + `,"firmware":"` + fw + `","dtb":"` + dir + `/nonesuch"`, "dtb"},
	} {
		cfg := load(t, "", `"et":{`+tc.stanza+`}`)
		tg, err := Find(cfg, "et", nil, log)
		if err != nil {
			t.Fatalf("%s: %v", tc.stanza, err)
		}
		_, _, err = tg.Open(false)
		if err == nil || !strings.Contains(err.Error(), "targets.et") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: open: err = %v, want targets.et and %q", tc.stanza, err, tc.want)
		}
	}
}

func TestETSoC1Checks(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	cfg := load(t, "", `"et":{"style":"etsoc1","host":"root@card","console":"/dev/ttyUSB3"}`)
	tg, err := Find(cfg, "et", map[string]string{"harts": "2"}, log)
	if err != nil {
		t.Fatal(err)
	}
	if tg.Style != "etsoc1" || !tg.Typed || tg.Bench == nil {
		t.Errorf("target %+v", tg)
	}
	// without firmware it boots an ELF image, and refuses anything else
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatalf("open without firmware: %v", err)
	}
	defer closeIt()
	if _, err := runner.Run(t.Context(), boot.Job{Nonce: "n", Kernel: []byte("not an ELF image")}); err == nil || !strings.Contains(err.Error(), "no firmware") {
		t.Errorf("run of a kernel without firmware: %v", err)
	}
	basic, err := tg.Checks("")
	if err != nil || len(basic) != 1 || basic[0].Name != "boot" {
		t.Errorf("default checks %v, %v", basic, err)
	}
	et, err := tg.Checks("et")
	if err != nil || !slices.ContainsFunc(et, func(c boot.Check) bool { return c.Name == "smp" }) {
		t.Errorf("et checks of two harts: %v", err)
	}
}

func TestETSoC1WithADeviceTreeTakesNoCommandLine(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"fw", "dtb"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := load(t, "", `"et":{"style":"etsoc1","host":"root@card","console":"/dev/null","firmware":"`+dir+`/fw","dtb":"`+dir+`/dtb"}`)
	tg, err := Find(cfg, "et", nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if tg.BootArgs {
		t.Errorf("a device tree that was made takes the job's command line")
	}
}

func TestUbootStanzaIsABoardOfItsOwn(t *testing.T) {
	_, pts := openPTY(t)
	log := slog.New(slog.DiscardHandler)
	cfg := load(t, "", `"bvf2":{"style":"uboot","serial":"`+pts+`","board_host":"lab@h2","power_unit":"bvf2-power@%s.service"}`)
	tg, err := Find(cfg, "bvf2", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if tg.Style != "uboot" || tg.Userland || tg.Script || !tg.BootArgs || tg.Lock != filepath.Join(cfg.StateDir, "lock-bvf2") {
		t.Errorf("target %+v", tg)
	}
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := runner.(*board.Board); !ok {
		t.Errorf("runner is a %T", runner)
	}
	closeIt()
	// a board has no default serial port, host or power
	if _, err := Find(load(t, "", `"bvf2":{"style":"uboot"}`), "bvf2", nil, log); err == nil || !strings.Contains(err.Error(), "is required") {
		t.Errorf("a stanza that does not say which board it is: err = %v", err)
	}
	// finding a machine does not touch it, opening it does
	tg, err = Find(load(t, "", `"bvf2":{"style":"uboot","serial":"/dev/nonesuch","board_host":"lab@h","power_unit":"p@%s.service"}`), "bvf2", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tg.Open(false); err == nil || !strings.Contains(err.Error(), "nonesuch") {
		t.Errorf("a board without a serial port: err = %v", err)
	}
}

func TestLabIsTheBoardOfAUbootTarget(t *testing.T) {
	cfg := load(t, "", `"b":{"style":"uboot","serial":"/dev/nonesuch","board_host":"lab@h","power_unit":"p@%s.service","userland_boot_args":"console=0 fs=x"}`+
		`,"vm":{"style":"qemu","arch":"riscv64"}`)
	lab, lock, err := Lab(cfg, "b")
	if err != nil {
		t.Fatal(err)
	}
	if lab.Serial != "/dev/nonesuch" || lab.UserlandArgs != "console=0 fs=x" || lock != filepath.Join(cfg.StateDir, "lock-b") {
		t.Errorf("lab %+v, lock %s", lab, lock)
	}
	if _, _, err := Lab(cfg, "vm"); err == nil || !strings.Contains(err.Error(), "style qemu") {
		t.Errorf("the lab of a qemu target: %v", err)
	}
	if _, _, err := Lab(cfg, "nope"); err == nil {
		t.Errorf("the lab of no target")
	}
}

func TestAgentStanza(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	// the jobs are the agent's: it takes a root and a script but not a
	// command line, and the board is not opened here
	cfg := load(t, "", `"b":{"style":"agent","host":"nixy@lab","proxy":"nc %h %p"}`)
	tg, err := Find(cfg, "b", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if !tg.Userland || !tg.Script || tg.BootArgs || tg.Typed || tg.Lock != "" {
		t.Errorf("target through an agent %+v", tg)
	}
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatal(err)
	}
	closeIt()
	if c, ok := runner.(*agent.Client); !ok || c.Timeout != 20*time.Minute {
		t.Errorf("runner is a %T %+v", runner, runner)
	}
	if _, _, err := tg.Open(true); err == nil {
		t.Errorf("typed at an agent's board")
	}
	for _, tc := range []struct{ stanza, want string }{
		{`"style":"agent"`, "host is required"},
		{`"style":"agent","host":"-oProxyCommand=x"`, "host"},
		{`"style":"agent","host":"nixy@lab","proxy":"a\nb"`, "proxy"},
		{`"style":"agent","host":"nixy@lab","timeout":"5s"`, "timeout"},
		{`"style":"agent","host":"nixy@lab","serial":"/dev/x"`, "serial"},
	} {
		if _, err := Find(load(t, "", `"b":{`+tc.stanza+`}`), "b", nil, log); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.stanza, err, tc.want)
		}
	}
}

func TestLockKeyNamesAFileOfTheStateDirectory(t *testing.T) {
	cfg := load(t, "", `"a":{"style":"qemu","arch":"riscv64","lock":"shared-vm"},"b":{"style":"qemu","arch":"riscv64"}`)
	log := slog.New(slog.DiscardHandler)
	a, err := Find(cfg, "a", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cfg.StateDir, "shared-vm"); a.Lock != want {
		t.Errorf("lock %q, want %q", a.Lock, want)
	}
	if b, err := Find(cfg, "b", nil, log); err != nil || b.Lock != "" {
		t.Errorf("a machine that is not shared has a lock: %q, %v", b.Lock, err)
	}
	for _, bad := range []string{`"../x"`, `"A"`, `7`, `"a/b"`} {
		cfg := load(t, "", `"a":{"style":"qemu","arch":"riscv64","lock":`+bad+`}`)
		if _, err := Find(cfg, "a", nil, log); err == nil || !strings.Contains(err.Error(), "lock") {
			t.Errorf("lock %s: err = %v", bad, err)
		}
	}
	// opening does not use up the stanza
	if a2, err := Find(cfg, "a", nil, log); err != nil || a2.Lock != a.Lock {
		t.Errorf("opened again: %v, %v", a2, err)
	}
}

func TestLockExcludesAndCreatesItsDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "lock-x")
	f, err := Lock(path, "board")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, "board"); err == nil || !strings.Contains(err.Error(), "board is in use") {
		t.Errorf("second lock: err = %v", err)
	}
	f.Close()
	g, err := Lock(path, "board")
	if err != nil {
		t.Fatalf("after the lock was released: %v", err)
	}
	g.Close()
}

// keyValues are the keys that have a value, as k=v.
func keyValues(keys []config.Key) string {
	var s []string
	for _, k := range keys {
		if k.Doc == "" || k.Type == "" {
			s = append(s, k.Name+" undocumented")
		}
		if k.Value != "" {
			s = append(s, k.Name+"="+k.Value)
		}
	}
	return strings.Join(s, " ")
}

func TestBuiltinTargetsBootTheCheckout(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"sys/src/9/port", "amd64", "nix/service"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "amd64/9pc64"), []byte("CHECKOUT KERNEL"), 0o644)
	t.Chdir(filepath.Join(root, "nix/service"))
	cfg := load(t, "", ``)
	bin := fakeQEMU(t, `echo "kernel $(cat $kernel)"; printf '%% '; exec sleep 30`)
	set := map[string]string{"binary": bin, "accel": "tcg", "linger": "50ms"}
	tg, err := Find(cfg, "qemu-amd64", set, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if tg.Style != "qemu" || !tg.Kernel || !tg.Typed || tg.Attended != "" || tg.Lock != "" {
		t.Errorf("target %+v", tg)
	}
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt()
	r, err := runner.Run(t.Context(), boot.Job{Nonce: "n"})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	if r.Lines[0].Text != "kernel CHECKOUT KERNEL" {
		t.Errorf("console %+v", r.Lines)
	}
	keys, err := Keys(cfg, "qemu-amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keyValues(keys), `arch="amd64" root="`+root+`"`; got != want {
		t.Errorf("keys %s, want %s", got, want)
	}
	// every built-in target is one, 386 a string too
	for _, a := range builtins {
		if _, err := Find(cfg, "qemu-"+a, nil, slog.New(slog.DiscardHandler)); err != nil {
			t.Errorf("qemu-%s: %v", a, err)
		}
	}
	// outside a checkout there is no root to boot
	t.Chdir(t.TempDir())
	if keys, _ := Keys(cfg, "qemu-amd64"); keyValues(keys) != `arch="amd64"` {
		t.Errorf("keys outside a checkout: %s", keyValues(keys))
	}
}

func TestSetReplacesTheStanzasKeys(t *testing.T) {
	cfg := load(t, "", `"vm":{"style":"qemu","arch":"riscv64","mem":"1G"}`)
	log := slog.New(slog.DiscardHandler)
	for _, tc := range []struct {
		set      map[string]string
		attended string
		err      string
	}{
		{set: map[string]string{"mem": "2G", "smp": "4", "no_net": "true", "service": "123", "arch": "386"}},
		{set: map[string]string{"display": "kitty"}, attended: "kitty"},
		{set: map[string]string{"serial": "file:/tmp/log"}, attended: "/tmp/log"},
		{set: map[string]string{"display": "vga"}, err: "x86"},
		{set: map[string]string{"cpus": "2"}, err: "cpus"},
		{set: map[string]string{"smp": "many"}, err: "smp"},
	} {
		tg, err := Find(cfg, "vm", tc.set, log)
		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%v: err = %v, want %q", tc.set, err, tc.err)
			}
		case err != nil:
			t.Errorf("%v: %v", tc.set, err)
		case !strings.Contains(tg.Attended, tc.attended) || (tc.attended == "") != (tg.Attended == ""):
			t.Errorf("%v: attended %q, want %q", tc.set, tg.Attended, tc.attended)
		}
	}
	// the stanza itself is as it was
	keys, err := Keys(cfg, "vm")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keyValues(keys), `arch="riscv64" mem="1G"`; got != want {
		t.Errorf("keys %s, want %s", got, want)
	}
}

func TestEveryKeyIsDocumented(t *testing.T) {
	cfg := load(t, "", `"et":{"style":"etsoc1","host":"root@card"},"b2":{"style":"uboot","baud":9600},"a":{"style":"agent","host":"nixy@lab"}`)
	for name, want := range map[string]string{
		"et": `host="root@card"`,
		"b2": `baud=9600`,
		"a":  `host="nixy@lab"`,
	} {
		keys, err := Keys(cfg, name)
		if err != nil {
			t.Fatal(err)
		}
		got := keyValues(keys)
		if strings.Contains(got, "undocumented") || !strings.Contains(got, want) {
			t.Errorf("%s: keys %s, want %s among them", name, got, want)
		}
	}
}

func TestTheBoardTakesSetAndATypist(t *testing.T) {
	_, pts := openPTY(t)
	log := slog.New(slog.DiscardHandler)
	cfg := load(t, "", `"b":{"style":"uboot","serial":"/dev/nonesuch","board_host":"lab@h","power_unit":"p@%s.service"}`)
	tg, err := Find(cfg, "b", map[string]string{"serial": pts, "baud": "9600"}, log)
	if err != nil {
		t.Fatal(err)
	}
	runner, closeIt, err := tg.Open(true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt()
	if b, ok := runner.(*board.Board); !ok || b.Input == nil {
		t.Errorf("runner %T, not a board that can be typed at", runner)
	}
	if _, err := Find(cfg, "b", map[string]string{"host": "x@y"}, log); err == nil {
		t.Errorf("set a key that is not the board's")
	}
}
