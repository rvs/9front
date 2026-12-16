package etsoc1

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"nixy/internal/bench"
	"nixy/internal/boot"
)

// With NIXY_FAKE_SSH set the test binary is ssh: it runs the command
// with sh here, where et-maxion is a script that keeps what it is
// given in $NIXY_FAKE_DIR.
func TestMain(m *testing.M) {
	if os.Getenv("NIXY_FAKE_SSH") == "" {
		os.Exit(m.Run())
	}
	cmd := exec.Command("sh", "-c", os.Args[len(os.Args)-1])
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		os.Exit(255)
	}
}

const fakeETMaxion = `#!/bin/sh
case $1 in
boot)
	shift
	for a in "$@"; do
		case $a in *@*) cp "${a%@*}" "$NIXY_FAKE_DIR/" ;; esac
	done
	echo "$*" >"$NIXY_FAKE_DIR/args"
	echo "stopped (rm_max_warm=0x1), staging 4 image(s)"
	echo "started entry=0x8004200000 dtb=0x860f000000 harts=0xf flags=0x0, settled 2000 ms"
	echo "status=$NIXY_FAKE_STATUS latency=801568 us"
	[ -z "$NIXY_FAKE_TRAP" ] || echo "TRAP:   count=2 hart=1 mcause=0x2 mepc=0x8004200000 mtval=0x0"
	touch "$NIXY_FAKE_DIR/booted"
	;;
stop)
	touch "$NIXY_FAKE_DIR/stopped"
	;;
esac
`

const bootText = "OpenSBI v1.9\r\nmaxion: Sv48 active, satp 0x900000000860052d\r\n" +
	"maxion: kernel 0x8600000000..0x8600530000\r\ncpu0: 1000MHz Esperanto ET-SoC-1 Maxion: 9front\r\n" +
	"1024M memory: 300M kernel data, 700M user, 2000M swap\r\n" +
	"sbi started hart 1; cpu1: hart 1 online\r\nrtc: no host time sample\r\n" +
	"bootargs is (tcp, tls, il, local!device)[]\r\n"

// answers are the fake shell's replies, by the start of the command.
var answers = map[string]string{
	"for(c in 0 1)":                    "cpu 0 riscv64 1000\r\ncpu 1 riscv64 1000\r\n",
	"cat /dev/cputype":                 "riscv64 1000\r\nidle wfi, sending IPIs\r\nvendor 0x00000000000005e5\r\n",
	"sleep 3 & sleep 1;":               "1+0 records in\r\n1+0 records out\r\nsleep done\r\n",
	"xd -b":                            "0000000  d0 0d fe ed 00 00\r\n",
	"cat '#r/rtcctl'":                  "source cold reset\r\n",
	"awk -F/":                          "user ok\r\n",
	"echo a000":                        "len 400\r\n",
	"{for(i in 1 2 3 4 5 6 7 8) {sys":  "busy 2 of 2\r\n",
	"{for(i in 1 2 3 4 5 6 7 8) {fsum": "fp 8 of 8\r\n",
	"{w; w; w}":                        "ratio 1.6\r\nratio 1.7\r\nratio 1.5\r\nforks scale\r\n",
}

type fakeCard struct {
	card  *Card
	dir   string
	typed chan string
}

func newCard(t *testing.T, status string, answers map[string]string) *fakeCard {
	return newCardBoot(t, status, answers, bootText)
}

// newCardBoot is a card whose kernel prints boot when started.
func newCardBoot(t *testing.T, status string, answers map[string]string, boot string) *fakeCard {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o755)
	if err := os.WriteFile(filepath.Join(bin, "et-maxion"), []byte(fakeETMaxion), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("NIXY_FAKE_SSH", "1")
	t.Setenv("NIXY_FAKE_DIR", dir)
	t.Setenv("NIXY_FAKE_STATUS", status)
	m, console := openPTY(t)
	_, sp := openPTY(t)
	f := &fakeCard{
		card: &Card{Host: "root@card", SSH: os.Args[0], Console: console, SP: sp,
			Timeout: 2 * time.Second, TypeDelay: time.Microsecond,
			// nothing else here runs this, unlike DefaultBusy's
			// gtest in an editor's command line
			Busy: []string{"no-workload-" + strconv.Itoa(os.Getpid())}},
		dir:   dir,
		typed: make(chan string, 100),
	}
	go f.play(m, boot, answers)
	return f
}

// play is the card: once booted it prints boot and runs a shell
// that echoes what is typed and answers from answers.
func (f *fakeCard) play(m *os.File, boot string, answers map[string]string) {
	for {
		if _, err := os.Stat(filepath.Join(f.dir, "booted")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.WriteString(boot)
	in := bufio.NewReader(m)
	for {
		line, err := in.ReadString('\r')
		if err != nil {
			return
		}
		line = strings.TrimSuffix(line, "\r")
		f.typed <- line
		reply := ""
		if line != "!rc" {
			for k, v := range answers {
				if strings.HasPrefix(line, k) {
					reply = v
				}
			}
			reply += "END\r\n"
		}
		m.WriteString(line + "\r\n" + reply + "% ")
	}
}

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

var images = Images{Firmware: []byte("opensbi"), Kernel: []byte("9maxion"), DTB: []byte("dtb")}

func names(rs []boot.Result) string {
	var s []string
	for _, r := range rs {
		v := "ok"
		if r.Err != nil {
			v = r.Err.Error()
		}
		s = append(s, r.Name+":"+v)
	}
	return strings.Join(s, " ")
}

func TestRunPasses(t *testing.T) {
	f := newCard(t, "0", answers)
	out := filepath.Join(f.dir, "out")
	var reported []boot.Result
	rs, err := f.card.Run(context.Background(), images, ETChecks(Layout{Harts: 2}), out, func(r boot.Result) { reported = append(reported, r) })
	if err != nil {
		t.Fatal(err)
	}
	want := "boot:ok cputype:ok dtb:ok rtc:ok memory:ok regs:ok longline:ok smp:ok forkwake:ok fpswitch:ok"
	if names(rs) != want || names(reported) != want {
		t.Fatalf("%s\n%s", names(rs), names(reported))
	}
	// The images were staged, checked and booted at their addresses,
	// with a cleared configuration page, and the cores stopped after.
	for n, b := range map[string][]byte{"fw_jump.bin": images.Firmware, "kernel": images.Kernel,
		"maxion.dtb": images.DTB, "clear-conf.bin": make([]byte, ClearConfSize)} {
		got, err := os.ReadFile(filepath.Join(f.dir, n))
		if err != nil || string(got) != string(b) {
			t.Errorf("%s: %d bytes, %v", n, len(got), err)
		}
	}
	args, _ := os.ReadFile(filepath.Join(f.dir, "args"))
	if !strings.Contains(string(args), "fw_jump.bin@0x8004200000 kernel@0x8600200000 maxion.dtb@0x860f000000 clear-conf.bin@0x8600010000 --dtb 0x860f000000 --harts 0xf") {
		t.Errorf("et-maxion %s", args)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "stopped")); err != nil {
		t.Error("the Maxion was not stopped")
	}
	if m, _ := filepath.Glob("/tmp/nixy-maxion.*"); len(m) != 0 {
		t.Errorf("staging left %v", m)
	}
	log, _ := os.ReadFile(filepath.Join(out, "console.log"))
	if !strings.Contains(string(log), "OpenSBI v1.9") || !strings.Contains(string(log), "[check fpswitch: PASS]") {
		t.Errorf("console log %q", log)
	}
	elog, _ := os.ReadFile(filepath.Join(out, "et-maxion.log"))
	if !strings.Contains(string(elog), "status=0 ") {
		t.Errorf("et-maxion log %q", elog)
	}
	if _, err := os.Stat(filepath.Join(out, "sp.log")); err != nil {
		t.Error(err)
	}
}

func TestRunStopsAtTheFirstFailure(t *testing.T) {
	a := map[string]string{}
	for k, v := range answers {
		a[k] = v
	}
	a["cat '#r/rtcctl'"] = "source host\r\n"
	f := newCard(t, "0", a)
	rs, err := f.card.Run(context.Background(), images, ETChecks(Layout{Harts: 2}), filepath.Join(f.dir, "out"), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `boot:ok cputype:ok dtb:ok rtc:"cat '#r/rtcctl'" lacks "cold reset" memory:not run regs:not run longline:not run smp:not run forkwake:not run fpswitch:not run`
	if names(rs) != want {
		t.Fatalf("%s", names(rs))
	}
	if _, err := os.Stat(filepath.Join(f.dir, "stopped")); err != nil {
		t.Error("the Maxion was not stopped")
	}
}

func TestRunFailsWhenTheCoresDoNotStart(t *testing.T) {
	f := newCard(t, "5", answers)
	f.card.Timeout = 20 * time.Second
	start := time.Now()
	_, err := f.card.Run(context.Background(), images, ETChecks(Layout{}), filepath.Join(f.dir, "out"), nil)
	if err == nil || !strings.Contains(err.Error(), "et-maxion: status=5") {
		t.Fatalf("%v", err)
	}
	if time.Since(start) > 10*time.Second {
		log, _ := os.ReadFile(filepath.Join(f.dir, "out", "console.log"))
		t.Errorf("took %v: the boot check waited out its timeout: %q", time.Since(start), log)
	}
}

func TestBusyCardIsLeftAlone(t *testing.T) {
	f := newCard(t, "0", answers)
	f.card.Busy = []string{"sleep 3141"}
	busy := exec.Command("sleep", "3141")
	busy.Start()
	defer busy.Process.Kill()
	_, err := f.card.Run(context.Background(), images, ETChecks(Layout{}), filepath.Join(f.dir, "out"), nil)
	if err == nil || !strings.Contains(err.Error(), "the card is busy: ") || !strings.Contains(err.Error(), "sleep 3141") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "booted")); err == nil {
		t.Error("booted a busy card")
	}
}

func TestPattern(t *testing.T) {
	if p := pattern([]string{"campaign", "gtest"}); p != "[c]ampaign|[g]test" {
		t.Error(p)
	}
}

func TestSelect(t *testing.T) {
	all := ETChecks(Layout{Harts: 4})
	r, err := boot.SelectChecks(all, []string{"smp", "boot", "rtc"})
	if err != nil || len(r) != 3 || r[0].Name != "boot" || r[1].Name != "smp" || r[2].Name != "rtc" {
		t.Errorf("%v %v", r, err)
	}
	if _, err := boot.SelectChecks(all, []string{"mxp"}); err == nil {
		t.Error("selected mxp")
	}
	for _, c := range ETChecks(Layout{}) {
		if c.Name == "smp" {
			t.Error("smp check on one hart")
		}
	}
}

func TestLayouts(t *testing.T) {
	if _, err := exec.LookPath(DTC); err != nil {
		t.Skip("no dtc")
	}
	for _, tt := range []struct {
		l         Layout
		args, mem string
		reserved  bool
	}{
		{Layout{}, "console=0 user=glenda *ncpu=1 *uartpoll=1", "reg = <0x86 0 0 0x40000000>;", false},
		{Layout{All: true, Harts: 4}, "console=0 user=glenda *ncpu=4 *uartpoll=1 *kernelpercent=3", "reg = <0x80 0 0x6 0>;", true},
		{Layout{Harts: 2, BootArgs: "console=0 *ncpu=2"}, "console=0 *ncpu=2", "reg = <0x86 0 0 0x40000000>;", false},
	} {
		src, err := tt.l.DTS()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(src, `bootargs = "`+tt.args+`";`) || !strings.Contains(src, tt.mem) ||
			strings.Contains(src, "firmware@8000000000") != tt.reserved {
			t.Errorf("%+v:\n%s", tt.l, src)
		}
		dtb, err := tt.l.DTB(context.Background())
		if err != nil || len(dtb) < 1000 || string(dtb[:4]) != "\xd0\x0d\xfe\xed" {
			t.Errorf("%+v: %d bytes, %v", tt.l, len(dtb), err)
		}
	}
	for _, l := range []Layout{{Harts: 5}, {BootArgs: `a"b`}} {
		if _, err := l.DTS(); err == nil {
			t.Errorf("%+v accepted", l)
		}
	}
	if m := (Layout{All: true}).Mem(); m != 32<<30-128<<20 {
		t.Error(m)
	}
}

func TestCorruptStagingIsNotBooted(t *testing.T) {
	f := newCard(t, "0", answers)
	files := map[string][]byte{"fw_jump.bin": []byte("a"), "kernel": []byte("b"), "maxion.dtb": []byte("c"), "clear-conf.bin": []byte("d")}
	script := bootScript(images, files)
	files["kernel"] = []byte("B")
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = strings.NewReader(string(archive(files)))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "kernel: FAILED") {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "booted")); err == nil {
		t.Error("booted a corrupt kernel")
	}
}

func TestBenchChecks(t *testing.T) {
	bs, _ := bench.Select([]string{"awkint"})
	cs := Bench(bs)
	if len(cs) != 2 || cs[0].Name != "boot" || cs[1].Name != "bench" || cs[1].Script == nil {
		t.Fatalf("%+v", cs)
	}
}

func TestBasicChecksAssumeNothingOfTheKernel(t *testing.T) {
	// not 9maxion: no Sv48, kernel address, clock or SoC in its boot
	other := "OpenSBI v1.4\r\nbootargs is (tcp, tls, il, local!device)[]\r\n"
	f := newCardBoot(t, "0", answers, other)
	rs, err := f.card.Run(context.Background(), images, BasicChecks(), filepath.Join(f.dir, "out"), nil)
	if err != nil || names(rs) != "boot:ok" {
		t.Errorf("basic: %s: %v", names(rs), err)
	}
	f = newCardBoot(t, "0", answers, other)
	rs, err = f.card.Run(context.Background(), images, ETChecks(Layout{}), filepath.Join(f.dir, "out"), nil)
	if err != nil || len(rs) == 0 || rs[0].Name != "boot" || rs[0].Err == nil {
		t.Errorf("et: %s: %v", names(rs), err)
	}
}

func TestChecksFor(t *testing.T) {
	l := Layout{Harts: 4}
	basic, err := ChecksFor(l, ProfileBasic)
	if err != nil || len(basic) != 1 || basic[0].Name != "boot" {
		t.Fatalf("basic: %+v %v", basic, err)
	}
	et, err := ChecksFor(l, ProfileET)
	if err != nil || len(et) <= len(basic) || et[0].Name != "boot" {
		t.Fatalf("et: %d checks, %v", len(et), err)
	}
	if et[0].Doc == basic[0].Doc {
		t.Error("the et boot check is the basic one")
	}
	if _, err := ChecksFor(l, "all"); err == nil || !strings.Contains(err.Error(), "no check profile all") {
		t.Errorf("%v", err)
	}
}
