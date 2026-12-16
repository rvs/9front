package etsoc1

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"nixy/internal/boot"
	"nixy/internal/console"
)

func newTarget(f *fakeCard) *Target {
	return &Target{
		Card:     *f.card,
		Firmware: images.Firmware,
		DTB:      images.DTB,
		Out:      filepath.Join(f.dir, "out"),
		Linger:   50 * time.Millisecond,
	}
}

func exists(f *fakeCard, name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, name))
	return err == nil
}

func TestTargetBootsTheJobsKernel(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("verdict %v (%s), healthy %v %s", r.Verdict, r.Reason, r.Healthy, r.Health)
	}
	for n, b := range map[string][]byte{"fw_jump.bin": images.Firmware, "kernel": images.Kernel, "maxion.dtb": images.DTB} {
		if got, err := os.ReadFile(filepath.Join(f.dir, n)); err != nil || string(got) != string(b) {
			t.Errorf("%s: %q, %v", n, got, err)
		}
	}
	if !exists(f, "stopped") {
		t.Error("the Maxion was not stopped")
	}
	if elog, _ := os.ReadFile(filepath.Join(tg.Out, "et-maxion.log")); !strings.Contains(string(elog), "status=0 ") {
		t.Errorf("et-maxion log %q", elog)
	}
	if _, err := os.Stat(filepath.Join(tg.Out, "sp.log")); err != nil {
		t.Error(err)
	}
}

func TestTargetJudgesByItsOwnAndTheJobsMarkers(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel, Pass: pattern1("cpu1: hart 1 online")})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("job's pass: %v, %+v", err, r.Result)
	}
	f = newCard(t, "0", answers)
	tg = newTarget(f)
	r, err = boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel, Fail: pattern1("rtc: no host")})
	if err != nil || r.Verdict != console.Fail {
		t.Fatalf("job's fail: %v, %+v", err, r.Result)
	}
}

func TestTargetFailsAKernelThatPanicsAndSilenceIsTheLabs(t *testing.T) {
	f := newCardBoot(t, "0", answers, "OpenSBI v1.4\r\npanic: no memory\r\n")
	r, err := boot.Run(t.Context(), newTarget(f), boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err != nil || r.Verdict != console.Fail || !strings.Contains(r.Reason, "panic: no memory") {
		t.Errorf("panic: %v, %+v", err, r.Result)
	}
	f = newCardBoot(t, "0", answers, "")
	tg := newTarget(f)
	tg.Timeout = 500 * time.Millisecond
	r, err = boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err != nil || r.Verdict != console.Infra {
		t.Errorf("silence: %v, %+v", err, r.Result)
	}
	if !exists(f, "stopped") {
		t.Error("a silent card was not stopped")
	}
}

func TestTargetThatCannotStartTheCoresIsAnError(t *testing.T) {
	f := newCard(t, "5", answers)
	t0 := time.Now()
	_, err := boot.Run(t.Context(), newTarget(f), boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err == nil || !strings.Contains(err.Error(), "et-maxion: status=5") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(t0) > 10*time.Second {
		t.Errorf("took %v", time.Since(t0))
	}
}

func TestTargetThatTrappedInTheBootStubIsAnError(t *testing.T) {
	f := newCard(t, "0", answers)
	t.Setenv("NIXY_FAKE_TRAP", "1")
	t0 := time.Now()
	_, err := boot.Run(t.Context(), newTarget(f), boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err == nil || !strings.Contains(err.Error(), "trapped in the boot stub: count=2 hart=1 mcause=0x2 mepc=0x8004200000") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(t0) > 10*time.Second {
		t.Errorf("took %v", time.Since(t0))
	}
}

func TestCheckStarted(t *testing.T) {
	const started = "started entry=0x8004200000 dtb=0x860f000000 harts=0xf flags=0x0, settled 2000 ms\n"
	for _, tc := range []struct{ out, want string }{
		{started + "status=0 latency=1 us\nparams: entry=0x8004200000\nnext:   marker=0x7a6d0010\n", ""},
		{"stopped\net-maxion: no response from the SP\n", "did not start the cores: et-maxion: no response"},
		{started + "status=5 latency=1 us\n", "et-maxion: status=5"},
		{started + "status=0 latency=1 us\nTRAP:   count=1 hart=0 mcause=0x5 mepc=0x8004200010 mtval=0x0\n", "trapped in the boot stub: count=1 hart=0 mcause=0x5"},
	} {
		err := checkStarted(tc.out)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%q: %v, want %q", tc.out, err, tc.want)
		}
	}
}

func TestTargetKeepLeavesTheMaxionRunning(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	tg.Keep = true
	r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel})
	if err != nil || r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	if exists(f, "stopped") {
		t.Error("stopped a Maxion that was to be kept")
	}
}

func TestTargetLeavesABusyCardAlone(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	tg.Busy = []string{"sleep 3141"}
	busy := exec.Command("sleep", "3141")
	busy.Start()
	defer busy.Process.Kill()
	if _, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel}); err == nil || !strings.Contains(err.Error(), "the card is busy") {
		t.Errorf("busy: %v", err)
	}
	if ok, why := tg.Recover(t.Context()); ok || !strings.Contains(why, "busy") {
		t.Errorf("recover: %v %q", ok, why)
	}
	// the guard is the lab's to say: its failure is the card's
	tg = newTarget(f)
	tg.Guard = "echo someone is logged in; exit 1"
	if _, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel}); err == nil || !strings.Contains(err.Error(), "guard: exit status 1: someone is logged in") {
		t.Errorf("guard: %v", err)
	}
	if exists(f, "booted") || exists(f, "stopped") {
		t.Error("touched a card that was not free")
	}
	tg.Guard = "true"
	if r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel}); err != nil || r.Verdict != console.Pass {
		t.Errorf("guard that passes: %v, %+v", err, r.Result)
	}
}

func TestTargetMakesTheTreeOfTheJobsBootArgs(t *testing.T) {
	if _, err := exec.LookPath(DTC); err != nil {
		t.Skip("no dtc")
	}
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	tg.DTB = nil
	tg.Layout = Layout{Harts: 2}
	args := "console=0 user=glenda *ncpu=2 service=terminal"
	r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel, BootArgs: args})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	dtb, err := os.ReadFile(filepath.Join(f.dir, "maxion.dtb"))
	if err != nil || string(dtb[:4]) != "\xd0\x0d\xfe\xed" || !strings.Contains(string(dtb), args) {
		t.Errorf("tree: %d bytes, %v", len(dtb), err)
	}
	if dts, _ := os.ReadFile(filepath.Join(tg.Out, "maxion.dts")); !strings.Contains(string(dts), args) {
		t.Errorf("source %q", dts)
	}
}

func TestTargetNeedsWhatItBoots(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	tg.Firmware = nil
	if _, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel}); err == nil || !strings.Contains(err.Error(), "no firmware") {
		t.Errorf("no firmware: %v", err)
	}
	tg = newTarget(f)
	if _, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n"}); err == nil || !strings.Contains(err.Error(), "no kernel") {
		t.Errorf("no kernel: %v", err)
	}
	if exists(f, "booted") {
		t.Error("booted nothing")
	}
}

func TestTargetBootsAnELFImageAlone(t *testing.T) {
	f := newCardBoot(t, "0", answers, "[MAXION] boot stub, hart 0\r\ntamago/riscv64 (go1.27.4)\r\nGOMAXPROCS=4\r\n> ")
	tg := newTarget(f)
	tg.Firmware, tg.DTB = nil, nil
	img := leadELF(0x800800f000, 0x800800f080, []byte("kotama"), 0x1000)
	r, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: img, Pass: pattern1("GOMAXPROCS=4")})
	if err != nil || r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	// the memory image is the one file, loaded where the header says
	// and entered where it says, with no OpenSBI, tree or clear page
	flat, err := Flatten(img)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(f.dir, "kernel")); err != nil || string(got) != string(flat.Image) {
		t.Errorf("kernel: %d bytes, %v", len(got), err)
	}
	for _, n := range []string{"fw_jump.bin", "maxion.dtb", "clear-conf.bin"} {
		if exists(f, n) {
			t.Errorf("staged %s for an image that runs by itself", n)
		}
	}
	if _, err := os.Stat(filepath.Join(tg.Out, "maxion.dts")); err == nil {
		t.Error("made a device tree for an image that runs by itself")
	}
	if args, _ := os.ReadFile(filepath.Join(f.dir, "args")); string(args) != "kernel@0x800800f000 --entry 0x800800f080 --harts 0xf --settle 2000\n" {
		t.Errorf("et-maxion %s", args)
	}
	if !exists(f, "stopped") {
		t.Error("the Maxion was not stopped")
	}
}

func TestTargetBootsAnELFImageWithNoCommandLine(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	tg.Firmware = nil
	_, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: leadELF(0x800800f000, 0x800800f080, []byte("kotama"), 0), BootArgs: "console=0"})
	if err == nil || !strings.Contains(err.Error(), "no command line") {
		t.Errorf("err = %v", err)
	}
	if exists(f, "booted") || exists(f, "stopped") {
		t.Error("touched the card")
	}
}

func TestTargetRefusesABrokenELFImageBeforeTouchingTheCard(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	x86 := leadELF(0x800800f000, 0x800800f080, []byte("kotama"), 0)
	x86[18], x86[19] = 0x3e, 0
	for name, img := range map[string][]byte{"x86": x86, "truncated": leadELF(0x800800f000, 0x800800f080, nil, 0)[:50]} {
		_, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: img})
		if err == nil || !strings.HasPrefix(err.Error(), "etsoc1: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if exists(f, "booted") || exists(f, "stopped") {
		t.Error("touched the card")
	}
}

func TestTargetRefusesTheELFOf9front(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	// 9maxion.elf: linked and entered at the kernel's address
	_, err := boot.Run(t.Context(), tg, boot.Job{Nonce: "n", Kernel: leadELF(KernelAddr, KernelAddr, []byte("kernel"), 0x1000)})
	if err == nil || !strings.Contains(err.Error(), "where 9front's kernel goes: boot the flat 9maxion") {
		t.Errorf("err = %v", err)
	}
	if exists(f, "booted") || exists(f, "stopped") {
		t.Error("touched the card")
	}
}

func TestTargetRecoverStopsTheCores(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	if ok, why := tg.Recover(t.Context()); !ok || why != "" {
		t.Errorf("recover: %v %q", ok, why)
	}
	if !exists(f, "stopped") {
		t.Error("the Maxion was not stopped")
	}
}

func TestRunStopsAtAGuardThatFails(t *testing.T) {
	f := newCard(t, "0", answers)
	f.card.Guard = "exit 3"
	_, err := f.card.Run(t.Context(), images, BasicChecks(), filepath.Join(f.dir, "out"), nil)
	if err == nil || !strings.Contains(err.Error(), "etsoc1: guard: exit status 3") {
		t.Errorf("err = %v", err)
	}
	if exists(f, "booted") {
		t.Error("booted a card whose guard failed")
	}
}

func pattern1(s string) []*regexp.Regexp {
	return []*regexp.Regexp{regexp.MustCompile(regexp.QuoteMeta(s))}
}
