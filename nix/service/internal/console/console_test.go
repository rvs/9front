package console

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func rules() Rules {
	return Rules{
		Nonce: "n0nce",
		Pass:  []*regexp.Regexp{regexp.MustCompile(`BVF-SMOKE-PASS`)},
		Fail:  []*regexp.Regexp{regexp.MustCompile(`panic: `), regexp.MustCompile(`BVF-SMOKE-FAIL`)},
	}
}

func feed(c *Classifier, lines ...string) bool {
	for i, l := range lines {
		if c.Feed(Line{At: time.Duration(i) * time.Second, Text: l}) {
			return true
		}
	}
	return false
}

var job = []string{
	"PolarFire(R) SoC Hart Software Services (HSS) - version 0.99.36",
	"U-Boot 2022.01-linux4microchip+fpga-2023.02 (May 21 2024)",
	"Found U-Boot script /boot.scr",
	"BVF-LAB-JOB n0nce",
	"Bytes transferred = 3711136 (38a0a0 hex)",
	"## Flattened Device Tree blob at 8a000000",
	"Starting kernel ...",
}

func TestPass(t *testing.T) {
	c := NewClassifier(rules())
	if !feed(c, append(job, "Plan 9", "BVF-SMOKE-PASS")...) {
		t.Fatal("not done")
	}
	r := c.Result()
	if r.Verdict != Pass {
		t.Fatalf("verdict %v (%s)", r.Verdict, r.Reason)
	}
	if r.Stage != StageKernel {
		t.Errorf("stage %v", r.Stage)
	}
	if r.Stamps[StageKernel] != 6*time.Second {
		t.Errorf("kernel stamp %v", r.Stamps[StageKernel])
	}
}

func TestFailPatterns(t *testing.T) {
	for _, l := range []string{"panic: fault in kernel", "BVF-SMOKE-FAIL: 3 tests"} {
		c := NewClassifier(rules())
		if !feed(c, append(job, l)...) {
			t.Fatalf("%q: not done", l)
		}
		if r := c.Result(); r.Verdict != Fail || !strings.Contains(r.Reason, l) {
			t.Errorf("%q: %v %q", l, r.Verdict, r.Reason)
		}
	}
}

func TestMarkersBeforeKernelStartAreIgnored(t *testing.T) {
	// A pass marker printed by firmware or a previous boot proves nothing.
	c := NewClassifier(rules())
	if feed(c, "BVF-SMOKE-PASS", "panic: old", job[0], job[1], job[3], "BVF-SMOKE-PASS") {
		t.Fatalf("done early: %+v", c.Result())
	}
}

func TestWrongNonceIsNotOurJob(t *testing.T) {
	c := NewClassifier(rules())
	feed(c, job[0], job[1], "BVF-LAB-JOB stale", "Starting kernel ...", "BVF-SMOKE-PASS")
	if r := c.Finish(); r.Verdict != Infra {
		t.Fatalf("verdict %v %q", r.Verdict, r.Reason)
	}
}

func TestFinishClassifiesTimeouts(t *testing.T) {
	cases := []struct {
		lines   []string
		verdict Verdict
		stage   Stage
		reason  string
	}{
		{nil, Infra, StageNone, "no console output"},
		{job[:1], Infra, StageHSS, "U-Boot"},
		{job[:3], Infra, StageUBoot, "ci.scr"},
		{job[:4], Infra, StageJob, "kernel"},
		{job[:5], Infra, StageLoaded, "booti"},
		{job, Fail, StageKernel, "no pass marker"},
	}
	for _, tc := range cases {
		c := NewClassifier(rules())
		feed(c, tc.lines...)
		r := c.Finish()
		if r.Verdict != tc.verdict || r.Stage != tc.stage || !strings.Contains(r.Reason, tc.reason) {
			t.Errorf("after %d lines: %v/%v %q", len(tc.lines), r.Verdict, r.Stage, r.Reason)
		}
	}
}

func TestUBootRefusesKernel(t *testing.T) {
	c := NewClassifier(rules())
	if !feed(c, append(append([]string(nil), job[:5]...), "Bad Linux RISCV Image magic!")...) {
		t.Fatal("not done")
	}
	if r := c.Result(); r.Verdict != Fail || !strings.Contains(r.Reason, "U-Boot rejected") {
		t.Fatalf("%v %q", r.Verdict, r.Reason)
	}
}

func TestJobScriptFailures(t *testing.T) {
	for _, l := range []string{"BVF-LAB-LOAD-FAILED", "BVF-LAB-BOOTI-FAILED"} {
		c := NewClassifier(rules())
		if !feed(c, job[0], job[1], job[3], l) {
			t.Fatalf("%s: not done", l)
		}
		want := Infra
		if l == "BVF-LAB-BOOTI-FAILED" {
			want = Fail
		}
		if r := c.Result(); r.Verdict != want {
			t.Errorf("%s: %v %q", l, r.Verdict, r.Reason)
		}
	}
}

func TestFellThroughToLinux(t *testing.T) {
	c := NewClassifier(rules())
	if !feed(c, job[0], job[1], job[3], "[    0.000000] Linux version 6.1.33") {
		t.Fatal("not done")
	}
	if r := c.Result(); r.Verdict != Infra || !strings.Contains(r.Reason, "Linux") {
		t.Fatalf("%v %q", r.Verdict, r.Reason)
	}
}

func TestRealLinuxBootIsNotAJob(t *testing.T) {
	raw, err := os.ReadFile("testdata/linux-boot.raw")
	if err != nil {
		t.Fatal(err)
	}
	c := NewClassifier(rules())
	var s Splitter
	done := false
	s.Write(raw, 0, func(l Line) {
		if !done {
			done = c.Feed(l)
		}
	})
	r := c.Result()
	if !done || r.Verdict != Infra || r.Stage != StageUBoot || !strings.Contains(r.Reason, "Linux") {
		t.Fatalf("done=%v %v/%v %q", done, r.Verdict, r.Stage, r.Reason)
	}
}

func TestLoginStageForHealthChecks(t *testing.T) {
	raw, _ := os.ReadFile("testdata/linux-boot.raw")
	var s Splitter
	saw := false
	login := regexp.MustCompile(`BeagleV login:`)
	s.Write(raw, 0, func(l Line) { saw = saw || login.MatchString(l.Text) })
	s.Flush(0, func(l Line) { saw = saw || login.MatchString(l.Text) })
	if !saw {
		t.Fatal("login prompt not seen in the real capture")
	}
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"\x1b[0;32m  OK  \x1b[0m] Started": "  OK  ] Started",
		"a\x1b[2J\x1b[Hb":                  "ab",
		"tab\tkept":                        "tab\tkept",
		"bell\x07 nul\x00 del\x7f":         "bell nul del",
		"bad \xe2\x83& utf8":               "bad \ufffd\ufffd& utf8",
		"osc \x1b]0;title\x07 done":        "osc  done",
		"c1 \u009b31m csi":                 "c1 31m csi",
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitter(t *testing.T) {
	var s Splitter
	var got []Line
	emit := func(l Line) { got = append(got, l) }
	s.Write([]byte("one\r\ntw"), 1, emit)
	s.Write([]byte("o\rthree\n\nfour"), 2, emit)
	if len(got) != 4 {
		t.Fatalf("got %d lines: %+v", len(got), got)
	}
	want := []Line{{1, "one"}, {2, "two"}, {2, "three"}, {2, ""}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	s.Flush(3, emit)
	if len(got) != 5 || got[4] != (Line{3, "four"}) {
		t.Fatalf("flush: %+v", got)
	}
	s.Flush(4, emit)
	if len(got) != 5 {
		t.Fatal("empty flush emitted a line")
	}
}

func TestSplitterCapsLineLength(t *testing.T) {
	var s Splitter
	var got []Line
	s.Write([]byte(strings.Repeat("x", MaxLine*2+10)), 0, func(l Line) { got = append(got, l) })
	if len(got) != 2 || len(got[0].Text) != MaxLine {
		t.Fatalf("got %d lines", len(got))
	}
}

func TestUserlandStages(t *testing.T) {
	c := NewClassifier(rules())
	feed(c, withJob("init: starting /bin/rc", "BVF-LAB-TESTS-START other", "BVF-LAB-TESTS-START n0nce", "smoke: verify ok")...)
	r := c.Result()
	if r.Stage != StageTests || r.Verdict != Pending || r.Stamps[StageRoot] != 7*time.Second || r.Stamps[StageTests] != 9*time.Second {
		t.Fatalf("%+v", r)
	}
	if StageRoot.String() != "root mounted" || StageTests.String() != "userland tests" {
		t.Errorf("%v %v", StageRoot, StageTests)
	}

	// before the kernel neither counts
	c = NewClassifier(rules())
	feed(c, "init: starting /bin/rc", "BVF-LAB-TESTS-START n0nce")
	if c.Result().Stage != StageNone {
		t.Fatalf("%+v", c.Result())
	}
}

func TestUserlandTimeouts(t *testing.T) {
	for _, tc := range []struct {
		lines []string
		want  string
	}{
		{withJob("init: starting /bin/rc"), "the root was mounted but the tests never started"},
		{withJob("init: starting /bin/rc", "BVF-LAB-TESTS-START n0nce"), "the tests printed no result before the timeout"},
	} {
		c := NewClassifier(rules())
		feed(c, tc.lines...)
		if r := c.Finish(); r.Verdict != Fail || r.Reason != tc.want {
			t.Errorf("%+v", r)
		}
	}
}

func withJob(lines ...string) []string { return append(append([]string(nil), job...), lines...) }

func TestDirect(t *testing.T) {
	var j Judge = NewDirect(rules())
	if !feed(j.(*Classifier), "OpenSBI v1.7", "Plan 9", "init: starting /bin/rc", "BVF-LAB-TESTS-START n0nce", "BVF-SMOKE-PASS") {
		t.Fatal("not done")
	}
	r := j.Result()
	if r.Verdict != Pass || r.Stage != StageTests {
		t.Fatalf("verdict %v at %v (%s)", r.Verdict, r.Stage, r.Reason)
	}
	if r.Stamps[StageKernel] != 0 || r.Stamps[StageRoot] != 2*time.Second {
		t.Errorf("stamps %v", r.Stamps)
	}
}

func TestDirectIgnoresTheLoaderMarkers(t *testing.T) {
	// the board's banners mean nothing here, and a Linux line is no lab fault
	c := NewDirect(rules())
	if feed(c, "Hart Software Services", "U-Boot 2022.01", "Linux version 6.1") {
		t.Fatalf("decided: %+v", c.Result())
	}
	if r := c.Finish(); r.Verdict != Fail || r.Stage != StageKernel {
		t.Errorf("verdict %v at %v (%s)", r.Verdict, r.Stage, r.Reason)
	}
}

func TestDirectFailAndSilence(t *testing.T) {
	c := NewDirect(rules())
	if !feed(c, "Plan 9", "panic: kernel fault") || c.Result().Verdict != Fail {
		t.Errorf("panic: %+v", c.Result())
	}
	c = NewDirect(rules())
	if r := c.Finish(); r.Verdict != Infra || !strings.Contains(r.Reason, "did the machine start") {
		t.Errorf("silence: %+v", r)
	}
	c = NewDirect(rules())
	feed(c, "Plan 9", "init: starting /bin/rc")
	if r := c.Finish(); r.Verdict != Fail || r.Stage != StageRoot {
		t.Errorf("root, no tests: %+v", r)
	}
}
