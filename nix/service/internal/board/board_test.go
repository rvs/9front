package board

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/console"
	"bvflab/internal/uimage"
)

// fakeLab is a board, plug, UART and boot partition.  When powered on
// it reads and removes the staged ci.scr, as the board's boot.scr
// would, and plays a scenario.
type fakeLab struct {
	mu       sync.Mutex
	files    map[string][]byte
	calls    []string
	pending  []chunk // bytes the UART will deliver, in order
	started  time.Time
	scenario func(f *fakeLab, nonce string) []chunk
	onErr    error
	offErr   error
	cleared  int
}

type chunk struct {
	after time.Duration // since power on
	data  string
}

func (f *fakeLab) Stage(files map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stage")
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	for n, b := range files {
		f.files[n] = append([]byte(nil), b...)
	}
	return nil
}

func (f *fakeLab) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "clear")
	f.cleared++
	f.files = nil
	return nil
}

func (f *fakeLab) Off(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "off")
	f.pending = nil
	return f.offErr
}

func (f *fakeLab) On(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "on")
	if f.onErr != nil {
		return f.onErr
	}
	f.started = time.Now()
	nonce := ""
	if raw, ok := f.files["ci.scr"]; ok {
		img, err := uimage.ParseScript(raw)
		if err != nil {
			panic(err)
		}
		m := regexp.MustCompile(`echo BVF-LAB-JOB (\S+)`).FindStringSubmatch(img.Text)
		nonce = m[1]
	}
	f.pending = append(f.pending, f.scenario(f, nonce)...)
	delete(f.files, "ci.scr")
	return nil
}

func (f *fakeLab) Discard() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "discard")
	f.pending = nil
	return nil
}

func (f *fakeLab) ReadTimeout(b []byte, d time.Duration) (int, error) {
	f.mu.Lock()
	if len(f.pending) > 0 && time.Since(f.started) >= f.pending[0].after {
		c := f.pending[0]
		n := copy(b, c.data)
		if n < len(c.data) {
			f.pending[0].data = c.data[n:]
		} else {
			f.pending = f.pending[1:]
		}
		f.mu.Unlock()
		return n, nil
	}
	f.mu.Unlock()
	time.Sleep(min(d, 2*time.Millisecond))
	return 0, os.ErrDeadlineExceeded
}

func (f *fakeLab) callString() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, " ")
}

const linuxBoot = "Hart Software Services\r\nU-Boot 2022.01\r\n[    0.000000] Linux version 6.1.33\r\nBeagleV login: "

func jobBoot(nonce string, kernel ...string) []chunk {
	c := []chunk{
		{0, "\x00\xff garbage\r\nPolarFire(R) SoC Hart Software Services (HSS)\r\n"},
		{time.Millisecond, "U-Boot 2022.01-linux4microchip\r\nHit any key to stop autoboot:  0\r\n"},
		{2 * time.Millisecond, "BVF-LAB-JOB " + nonce + "\r\nBytes transferred = 3711136\r\nStarting kernel ...\r\n"},
	}
	for i, k := range kernel {
		c = append(c, chunk{time.Duration(3+i) * time.Millisecond, k})
	}
	return c
}

func cfg() Config {
	return Config{
		OffTime:      time.Millisecond,
		JobTimeout:   300 * time.Millisecond,
		Linger:       30 * time.Millisecond,
		LinuxTimeout: 300 * time.Millisecond,
		LinuxReady:   regexp.MustCompile(`login:`),
		Pass:         []*regexp.Regexp{regexp.MustCompile(`BVF-SMOKE-PASS`)},
		Fail:         []*regexp.Regexp{regexp.MustCompile(`panic: `)},
		BootArgs:     "console=0 *ncpu=4",
		LoadCmd:      "load mmc 0:${distro_bootpart}",
		KernelAddr:   "0x80200000",
		FDTAddr:      "0x8a000000",
		RecoverTries: 3,
		Dir:          "bvf/",
		DTB:          "board.dtb",
	}
}

func newBoard(f *fakeLab, c Config) *Board {
	return &Board{Config: c, Power: f, Console: f, Stager: f}
}

// scenarios: the first power-on runs the job, the second (recovery) Linux.
func twoBoots(job func(nonce string) []chunk, linux string) func(*fakeLab, string) []chunk {
	return func(f *fakeLab, nonce string) []chunk {
		if nonce != "" {
			return job(nonce)
		}
		if linux == "" {
			return nil
		}
		return []chunk{{0, linux}}
	}
}

func TestPassingJob(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk {
		return jobBoot(n, "Plan 9\r\n", "BVF-SMOKE-PASS\r\n")
	}, linuxBoot)}
	var raw bytes.Buffer
	kern := []byte("kernel-bytes")
	r, err := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "abc123", Kernel: kern, RawLog: &raw})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass {
		t.Fatalf("verdict %v: %s", r.Verdict, r.Reason)
	}
	if !r.Healthy {
		t.Errorf("board not back in Linux: %s", r.Health)
	}
	if got := f.callString(); got != "clear stage off discard on off discard on" {
		t.Errorf("calls: %s", got)
	}
	if !bytes.Contains(raw.Bytes(), []byte("\x00\xff garbage")) || !bytes.Contains(raw.Bytes(), []byte("BVF-SMOKE-PASS")) {
		t.Errorf("raw log incomplete: %q", raw.String())
	}
	if bytes.Contains(raw.Bytes(), []byte("BeagleV login")) {
		t.Error("recovery boot leaked into the job log")
	}
	if len(r.Lines) == 0 || r.Lines[len(r.Lines)-1].Text != "BVF-SMOKE-PASS" {
		t.Errorf("lines: %+v", r.Lines)
	}
}

// stallWriter is a raw log that blocks in each write.
type stallWriter struct{ d time.Duration }

func (w stallWriter) Write(b []byte) (int, error) {
	time.Sleep(w.d)
	return len(b), nil
}

// The watch ends with the verdict even if the board talks faster than
// the watch reads: the reader must not wait for a reader who has left.
func TestWatchEndsWhileTheConsoleIsFlooding(t *testing.T) {
	f := &fakeLab{scenario: func(*fakeLab, string) []chunk {
		c := []chunk{{0, "verdict\r\n"}}
		for range 3000 {
			c = append(c, chunk{0, "x"})
		}
		return c
	}}
	var cycled bool
	finished := make(chan error, 1)
	go func() {
		_, err := newBoard(f, cfg()).boot(context.Background(), &cycled, stallWriter{50 * time.Millisecond},
			time.Second, func(l console.Line) bool { return strings.Contains(l.Text, "verdict") }, nil)
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch hung at its end")
	}
}

func TestStagedFiles(t *testing.T) {
	var staged map[string][]byte
	f := &fakeLab{}
	f.scenario = func(f *fakeLab, nonce string) []chunk {
		if nonce != "" {
			staged = map[string][]byte{}
			for k, v := range f.files {
				staged[k] = v
			}
		}
		return nil
	}
	c := cfg()
	c.JobTimeout = 10 * time.Millisecond
	c.LinuxTimeout = 10 * time.Millisecond
	newBoard(f, c).Run(context.Background(), Job{Nonce: "n1", Kernel: []byte("K")})
	if string(staged["kernel"]) != "K" {
		t.Fatalf("kernel = %q", staged["kernel"])
	}
	img, err := uimage.ParseScript(staged["ci.scr"])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"echo BVF-LAB-JOB n1\n",
		`setenv bootargs "console=0 *ncpu=4"`,
		"load mmc 0:${distro_bootpart} 0x80200000 bvf/kernel",
		"load mmc 0:${distro_bootpart} 0x8a000000 bvf/board.dtb",
		"booti 0x80200000 - 0x8a000000",
		"BVF-LAB-BOOTI-FAILED",
		"BVF-LAB-LOAD-FAILED",
	} {
		if !strings.Contains(img.Text, want) {
			t.Errorf("ci.scr lacks %q:\n%s", want, img.Text)
		}
	}
	if _, ok := f.files["ci.scr"]; ok {
		t.Error("ci.scr left staged after the job")
	}
}

func TestPanicCapturesTheDumpThatFollows(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk {
		return append(jobBoot(n),
			chunk{3 * time.Millisecond, "panic: fault\r\n"},
			chunk{15 * time.Millisecond, "dumpstack\r\n"},
			chunk{25 * time.Millisecond, "pc=0x8020\r\n"},
			chunk{250 * time.Millisecond, "much later\r\n"})
	}, linuxBoot)}
	c := cfg()
	c.Linger = 60 * time.Millisecond
	r, err := newBoard(f, c).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Fail || !strings.Contains(r.Reason, "panic: fault") {
		t.Fatalf("%v %s", r.Verdict, r.Reason)
	}
	if last := r.Lines[len(r.Lines)-1].Text; last != "pc=0x8020" {
		t.Errorf("linger should end the capture after the dump; last line %q", last)
	}
	if r.Duration > 15*time.Millisecond {
		t.Errorf("duration %v should run to the verdict, not to the end of the linger", r.Duration)
	}
}

func TestLingerEndsWhenTheConsoleGoesQuiet(t *testing.T) {
	// No line arrives after the verdict, so only the ticker can end it.
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk {
		return jobBoot(n, "BVF-SMOKE-PASS\r\n")
	}, linuxBoot)}
	c := cfg()
	c.JobTimeout = time.Hour
	start := time.Now()
	r, err := newBoard(f, c).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v %v", r.Verdict, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("waited for the job timeout instead of the linger")
	}
}

func TestSilentKernelTimesOut(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk { return jobBoot(n) }, linuxBoot)}
	start := time.Now()
	r, err := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Fail || r.Stage != console.StageKernel {
		t.Fatalf("%v/%v %s", r.Verdict, r.Stage, r.Reason)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("timeout not honoured")
	}
}

func TestDeadBoardIsInfraAndUnhealthy(t *testing.T) {
	f := &fakeLab{scenario: func(*fakeLab, string) []chunk { return nil }}
	r, err := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Infra || r.Healthy {
		t.Fatalf("%v healthy=%v", r.Verdict, r.Healthy)
	}
	if !strings.Contains(r.Health, "login") {
		t.Errorf("health reason %q", r.Health)
	}
}

func TestStaleOutputBeforePowerOnIsIgnored(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk { return jobBoot(n) }, linuxBoot)}
	// Left over from an earlier boot; Discard must drop it.
	f.pending = []chunk{{0, "Starting kernel ...\r\nBVF-SMOKE-PASS\r\n"}}
	r, _ := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if r.Verdict == console.Pass {
		t.Fatal("stale output passed the job")
	}
}

func TestPowerFailureBeforeTheCycleUnstages(t *testing.T) {
	// The board is still in Linux, so the files can be removed.
	f := &fakeLab{offErr: errors.New("plug unreachable"), scenario: func(*fakeLab, string) []chunk { return nil }}
	_, err := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err == nil || !strings.Contains(err.Error(), "plug unreachable") {
		t.Fatalf("err = %v", err)
	}
	if f.files != nil {
		t.Error("files left staged")
	}
}

func TestPowerFailureAfterTheCycleIsAnError(t *testing.T) {
	f := &fakeLab{onErr: errors.New("plug unreachable"), scenario: func(*fakeLab, string) []chunk { return nil }}
	_, err := newBoard(f, cfg()).Run(context.Background(), Job{Nonce: "n", Kernel: []byte("K")})
	if err == nil || !strings.Contains(err.Error(), "plug unreachable") {
		t.Fatalf("err = %v", err)
	}
	if got := f.callString(); got != "clear stage off discard on" {
		t.Errorf("calls: %s", got)
	}
}

func TestCancelStopsPromptly(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk { return jobBoot(n) }, linuxBoot)}
	c := cfg()
	c.JobTimeout = time.Hour
	c.LinuxTimeout = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := newBoard(f, c).Run(ctx, Job{Nonce: "n", Kernel: []byte("K")})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("did not stop promptly")
	}
}

func TestRecoverReportsLinux(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(nil, linuxBoot)}
	ok, why := newBoard(f, cfg()).Recover(context.Background())
	if !ok {
		t.Fatalf("not healthy: %s", why)
	}
	if got := f.callString(); got != "off discard on" {
		t.Errorf("calls: %s", got)
	}
}

func TestRecoverConsumesALeftoverJob(t *testing.T) {
	// A job staged but never run boots on the first power cycle;
	// U-Boot removes it, so the next cycle reaches Linux.
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk { return jobBoot(n) }, linuxBoot)}
	f.Stage(map[string][]byte{"ci.scr": mustScript(t, "left")})
	f.calls = nil
	ok, why := newBoard(f, cfg()).Recover(context.Background())
	if !ok {
		t.Fatalf("not healthy: %s", why)
	}
	if got := f.callString(); got != "off discard on off discard on" {
		t.Errorf("calls: %s", got)
	}
}

func TestRecoverGivesUp(t *testing.T) {
	f := &fakeLab{scenario: func(*fakeLab, string) []chunk { return nil }}
	ok, why := newBoard(f, cfg()).Recover(context.Background())
	if ok || !strings.Contains(why, "3 power cycles") {
		t.Fatalf("ok=%v why=%q", ok, why)
	}
	if n := strings.Count(f.callString(), "on"); n != 3 {
		t.Errorf("%d power-ons", n)
	}
}

func mustScript(t *testing.T, nonce string) []byte {
	s, err := JobScript(cfg(), nonce)
	if err != nil {
		t.Fatal(err)
	}
	return uimage.Script(s, "t", time.Now())
}

func TestJobScriptRejectsUnsafeBootArgs(t *testing.T) {
	for _, a := range []string{`a"b`, "a\nb", "a;b", "${x}", `a\b`, "a#b"} {
		c := cfg()
		c.BootArgs = a
		if _, err := JobScript(c, "n"); err == nil {
			t.Errorf("accepted bootargs %q", a)
		}
	}
	if _, err := JobScript(cfg(), "bad nonce"); err == nil {
		t.Error("accepted a nonce with a space")
	}
	for _, l := range []string{"load mmc 0:1;reset", "load\nreset", `load "x"`} {
		c := cfg()
		c.LoadCmd = l
		if _, err := JobScript(c, "n"); err == nil {
			t.Errorf("accepted load command %q", l)
		}
	}
}

func TestJobOverridesBootArgsMarkersAndTimeout(t *testing.T) {
	var script string
	f := &fakeLab{}
	f.scenario = twoBoots(func(n string) []chunk {
		img, _ := uimage.ParseScript(f.files["ci.scr"])
		script = img.Text
		// the configured pass marker no longer passes; the job's does
		return jobBoot(n, "BVF-SMOKE-PASS\r\n", "init: starting /bin/rc\r\n", "BVF-LAB-TESTS-PASS "+n+"\r\n")
	}, linuxBoot)
	c := cfg()
	c.JobTimeout = 10 * time.Millisecond // too short; the job's own applies
	j := Job{Nonce: "n2", Kernel: []byte("K"),
		BootArgs: "console=0 nobootprompt=tcp fs=10.45.0.1",
		Pass:     []*regexp.Regexp{regexp.MustCompile(`^BVF-LAB-TESTS-PASS n2$`)},
		Fail:     []*regexp.Regexp{regexp.MustCompile(`bootargs is`)},
		Timeout:  time.Second,
	}
	r, err := newBoard(f, c).Run(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || r.Stage != console.StageRoot {
		t.Fatalf("%v/%v %s", r.Verdict, r.Stage, r.Reason)
	}
	if !strings.Contains(script, `setenv bootargs "console=0 nobootprompt=tcp fs=10.45.0.1"`) {
		t.Errorf("ci.scr:\n%s", script)
	}

	j.BootArgs = `console=0 "; reset`
	if _, err := newBoard(f, c).Run(context.Background(), j); err == nil {
		t.Error("unsafe job bootargs accepted")
	}
}
