package bench

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestScript(t *testing.T) {
	s := Script(Benches)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	// the prelude, a function each, a call each on one hart, a call
	// each but sleep's on all, the end
	if len(lines) != 9+3+len(Benches)+len(Benches)+len(Benches)-1+1 || lines[len(lines)-1] != "echo BENCH-DONE" {
		t.Fatalf("%d lines:\n%s", len(lines), s)
	}
	for _, b := range Benches {
		if !strings.Contains(s, "\nfn "+fnName(b)+" { "+b.Fn+" }\n") || !strings.Contains(s, "\nbench one "+b.Name+" "+fnName(b)+"\n") {
			t.Errorf("%s missing", b.Name)
		}
		if all := strings.Contains(s, "\nbench all "+b.Name+" "); all == b.OneOnly {
			t.Errorf("%s: on all harts %v", b.Name, all)
		}
		if b.Doc == "" || strings.ContainsAny(b.Fn, "\n\r") {
			t.Errorf("%s: no doc, or a multi-line command", b.Name)
		}
	}
	// every run on one hart comes before any on all
	if one, all := strings.LastIndex(s, "\nbench one "), strings.Index(s, "\nbench all "); one > all {
		t.Errorf("one after all:\n%s", s)
	}
	// a copy wires itself, in a new rc whose $pid is its own
	for _, want := range []string{
		"fn on { rfork e; bh=$1 bf=$2 rc -c 'echo wired $bh >/proc/$pid/ctl; $bf' }",
		"fn one { on 0 $1 }",
		"fn all { for(h in $harts) { on $h $1 & }; wait }",
		"wiredon 0",
		"wiredon $harts($#harts)",
		"wiredall",
	} {
		if !strings.Contains(s, "\n"+want+"\n") {
			t.Errorf("no %q", want)
		}
	}
	if fnName(Bench{Name: "a-b"}) != "b_a_b" {
		t.Error(fnName(Bench{Name: "a-b"}))
	}
}

func TestSelect(t *testing.T) {
	bs, err := Select([]string{"fork", "sleep"})
	if err != nil || len(bs) != 2 || bs[0].Name != "fork" {
		t.Errorf("%v %v", bs, err)
	}
	if _, err := Select([]string{"dhrystone"}); err == nil {
		t.Error("selected dhrystone")
	}
}

// console is what a typed session prints: the echoed commands, whose
// $n and $t0(2) are not numbers, prompts, and the results.
func console(sleepHost time.Duration) []Line {
	at := time.Duration(0)
	var l []Line
	add := func(s string) {
		at += 100 * time.Millisecond
		l = append(l, Line{At: at, Text: s + "\r"})
	}
	add("% fn bench { if(~ $1 one) n=1; if not n=$#harts; echo BENCH-START $2 $1; t0=`{cat /dev/time}; o=`{$1 $3}; t1=`{cat /dev/time}; echo BENCH $2 $1 $n $t0(2) $t1(2) $o }; echo E^ND")
	add("END")
	add("% echo BENCH-CPU `{cat /dev/cputype}; echo BENCH-NCPU $#harts")
	add("BENCH-CPU riscv64 1000 ext wfi")
	add("BENCH-NCPU 4")
	add("% fn wiredon { s0=`{awk '{ print $4 }' /dev/sysstat}; on $1 b_wired; echo BENCH-WIRED $1 `{awk -v 's='^$\"s0 'BEGIN { split(s, a, \" \") } { d = $4 - a[NR]; if(d > m) { m = d; c = $1 } } END { print c }' /dev/sysstat} }; echo E^ND")
	add("% wiredon 0; echo E^ND")
	add("BENCH-WIRED 0 1000 2000 0")
	add("BENCH-WIRED 3 1000 2500 3")
	add("% fn wiredall { s0=`{awk '{ print $4 }' /dev/sysstat}; all b_wired; echo BENCH-WIRED all `{awk 'x' /dev/sysstat} }; echo E^ND")
	add("BENCH-WIRED all 0 2999 4")
	add("% bench one sleep b_sleep; echo E^ND")
	add("BENCH-START sleep one")
	at += sleepHost
	add("BENCH sleep one 1 1000000000000000000 1000000005000000000")
	add("% bench one awkint b_awkint; echo E^ND")
	add("BENCH-START awkint one")
	add("BENCH awkint one 1 2000000000000000000 2000000001500000000 2999997")
	add("% BENCH-START awkfp one")
	add("BENCH awkfp one 1 0 2000000000 168655124.561")
	add("BENCH-START awkint all")
	add("BENCH awkint all 4 0 2000000000 2999997 2999997 2999997 2999997")
	add("BENCH-START awkfp all")
	add("BENCH awkfp all 4 0 2000000000 168655124.562 168655124.562 168655124.562")
	return l
}

func TestParse(t *testing.T) {
	bs, _ := Select([]string{"sleep", "awkint", "awkfp"})
	r, err := Parse(console(5*time.Second), bs)
	if err != nil {
		t.Fatal(err)
	}
	if r.CPU != "riscv64 1000 ext wfi" || r.NCPU != 4 || r.MHz() != 1000 || len(r.Results) != 5 || fmt.Sprint(r.Wired) != "[0 3]" {
		t.Fatalf("%+v", r)
	}
	s, i, f, i4, f4 := r.Results[0], r.Results[1], r.Results[2], r.Results[3], r.Results[4]
	if s.Mode != One || s.Copies != 1 || s.Seconds != 5 || s.Host < 5 || s.Host > 5.2 || s.Err != "" {
		t.Errorf("sleep %+v", s)
	}
	if i.Seconds != 1.5 || i.Output != "2999997" || i.Err != "" {
		t.Errorf("awkint %+v", i)
	}
	if f.Seconds != 2 || f.Err != `printed "168655124.561", want "168655124.562"` {
		t.Errorf("awkfp %+v", f)
	}
	if i4.Mode != All || i4.Copies != 4 || i4.Seconds != 2 || i4.Err != "" {
		t.Errorf("awkint on all %+v", i4)
	}
	if x := r.Scale(i4); x != 3 {
		t.Errorf("awkint scales %v", x)
	}
	if r.Scale(i) != 0 {
		t.Error("one scales")
	}
	// a copy missing
	if f4.Mode != All || !strings.Contains(f4.Err, "want \"168655124.562 168655124.562 168655124.562 168655124.562\"") {
		t.Errorf("awkfp on all %+v", f4)
	}
	if _, err := Parse(console(0), Benches); err == nil || err.Error() != "bench: no result for string on one" {
		t.Errorf("%v", err)
	}
	bs, _ = Select([]string{"awkint", "string"})
	if _, err := Parse(console(0)[:22], bs); err == nil || err.Error() != "bench: no result for string on one" {
		t.Errorf("%v", err)
	}
}

func TestParseWiring(t *testing.T) {
	bs, _ := Select([]string{"sleep"})
	l := console(0)
	for i := range l {
		if l[i].Text == "BENCH-WIRED 3 1000 2500 3\r" {
			l[i].Text = "BENCH-WIRED 3 1000 2500 0\r"
		}
	}
	if _, err := Parse(l, bs); err == nil || err.Error() != "bench: a process wired to hart 3 made its system calls on 0" {
		t.Errorf("%v", err)
	}
	l = console(0)
	for i := range l {
		if l[i].Text == "BENCH-WIRED all 0 2999 4\r" {
			l[i].Text = "BENCH-WIRED all 0 2999 1\r"
		}
	}
	if _, err := Parse(l, bs); err == nil || err.Error() != "bench: wired to each of 4 harts at once, the copies ran on 1" {
		t.Errorf("%v", err)
	}
	// one after another
	l = console(0)
	for i := range l {
		if l[i].Text == "BENCH-WIRED all 0 2999 4\r" {
			l[i].Text = "BENCH-WIRED all 0 3000 4\r"
		}
	}
	if _, err := Parse(l, bs); err == nil || err.Error() != "bench: wired to each of 4 harts at once, the copies took 3µs, one alone 1.5µs: they did not run at once" {
		t.Errorf("%v", err)
	}
	var unchecked []Line
	for _, x := range console(0) {
		if !strings.HasPrefix(x.Text, "BENCH-WIRED") {
			unchecked = append(unchecked, x)
		}
	}
	if _, err := Parse(unchecked, bs); err == nil || err.Error() != "bench: wiring was not checked" {
		t.Errorf("%v", err)
	}
}

func TestLines(t *testing.T) {
	w := NewLines()
	now := w.start
	w.now = func() time.Time { return now }
	now = now.Add(time.Second)
	fmt.Fprint(w, "a\r\nb")
	now = now.Add(time.Second)
	fmt.Fprint(w, "c\nd")
	got := w.Lines()
	if len(got) != 2 || got[0] != (Line{time.Second, "a\r"}) || got[1] != (Line{2 * time.Second, "bc"}) {
		t.Errorf("%+v", got)
	}
}

func TestRates(t *testing.T) {
	for _, tt := range []struct {
		name   string
		copies int
		s      float64
		want   string
	}{
		{"memset", 1, 2, "512 MiB/s"},
		{"memset", 4, 2, "2.05e+03 MiB/s"},
		{"syscall", 1, 2, "5.00 µs/syscall"},
		{"syscall", 4, 2, "1.25 µs/syscall"},
		{"awkfp", 0, 0.4, "1 M sqrt/s"},
		{"sleep", 1, 5, ""},
	} {
		b, _ := find(Benches, tt.name)
		if got := b.Rate(tt.copies, tt.s); got != tt.want {
			t.Errorf("%s ×%d: %q, want %q", tt.name, tt.copies, got, tt.want)
		}
	}
}

func TestTables(t *testing.T) {
	a := &Run{Target: "maxion", CPU: "riscv64 1000", NCPU: 4, Results: []Result{
		{Name: "sleep", Mode: One, Copies: 1, Seconds: 5},
		{Name: "awkint", Mode: One, Copies: 1, Seconds: 1},
		{Name: "awkint", Mode: All, Copies: 4, Seconds: 2},
	}}
	b := &Run{Target: "bvf", CPU: "riscv64 600", NCPU: 4, Results: []Result{
		{Name: "sleep", Mode: One, Copies: 1, Seconds: 5},
		{Name: "awkint", Mode: One, Copies: 1, Seconds: 3},
		{Name: "awkint", Mode: All, Copies: 4, Seconds: 3},
	}}
	var buf bytes.Buffer
	Compare(&buf, a, b)
	// three times as fast on one hart, 1.8 times a clock; 1.5 on all
	for _, want := range []string{
		"awkint  1      1.000  3.000  1 M iterations/s  0.333 M iterations/s  3.00       1.80",
		"awkint  4      2.000  3.000  2 M iterations/s  1.33 M iterations/s   1.50       0.90",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("no %q in\n%s", want, buf.String())
		}
	}
	// a clock rate cputype does not give
	b.CPU = "riscv64 0"
	buf.Reset()
	Compare(&buf, a, b)
	if !strings.Contains(buf.String(), "awkint  1      1.000  3.000  1 M iterations/s  0.333 M iterations/s  3.00                           \n") {
		t.Errorf("per clock without b's:\n%s", buf.String())
	}
	b.SetMHz(0)
	b.SetMHz(600)
	buf.Reset()
	Compare(&buf, a, b)
	if b.MHz() != 600 || !strings.Contains(buf.String(), "3.00       1.80") {
		t.Errorf("\n%s", buf.String())
	}
	buf.Reset()
	Print(&buf, a)
	for _, want := range []string{"maxion: riscv64 1000, 4 cpus\n", "awkint  4      2.000          2 M iterations/s  2.00 of 4"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("no %q in\n%s", want, buf.String())
		}
	}
}
