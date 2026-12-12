// Package bench measures a 9front system's cores with programs that
// every riscv64 root has, even a kernel's RAM disk (awk, dd, rc, cat),
// so that the same binaries can run on the ET-SoC-1's Maxion and on
// the BeagleV-Fire's U54s and the times compare.
//
// The benchmarks are an rc script, one statement a line, so that it
// can be typed at a console a line at a time or run as a file.  Each
// benchmark runs twice: first one copy wired to hart 0 (One), then,
// after all of them have, one copy wired to each hart at once (All).
// A copy is a new rc that writes "wired h" to its /proc ctl file, which
// its children inherit.  Each run prints
//
//	BENCH-START name mode
//	BENCH name mode copies t0 t1 output...
//
// where t0 and t1 are /dev/time's nanoseconds before and after, and
// output is what the copies printed, which must be each one's expected
// result.  The lines' arrival times on the host, when known, check the
// system's clock: the sleep benchmark must take as long on both.
//
// First, the script checks that wiring works: it makes 40000 system
// calls wired to the first hart and to the last, and prints
//
//	BENCH-WIRED hart t0 t1 busiest
//
// where busiest is the hart /dev/sysstat counted the most calls on,
// and then makes them on every hart at once, printing
//
//	BENCH-WIRED all t0 t1 n
//
// where n is how many harts counted at least 40000 calls: all of them,
// unless the copies did not each get their own.  (They share /env,
// unless they fork it, and the last hart written to it wins.)  At once
// must take less than twice as long as on one hart: in rc, a loop's
// body needs braces for each copy to run in the background, rather
// than the loop.
package bench

import (
	"fmt"
	"strings"
)

// A Bench is one measurement.
type Bench struct {
	Name string
	Doc  string
	// Fn is the rc command, run as a function.
	Fn string
	// Want is what one copy must print, its words separated by
	// spaces.
	Want string
	// Work is how much one copy does, in Unit, for a rate; Per is
	// true for a time per unit (µs per system call) instead.
	Work float64
	Unit string
	Per  bool
	// OneOnly runs it only on one hart.
	OneOnly bool
}

// The modes: one copy wired to hart 0, or a copy wired to each hart.
const (
	One = "one"
	All = "all"
)

// Benches are the benchmarks, in the order they run.
var Benches = []Bench{
	{
		Name: "sleep",
		Doc:  "sleep 5: the clock check; the host must see 5 s too",
		Fn:   "sleep 5",
		Work: 5, Unit: "s", OneOnly: true,
	},
	{
		Name: "awkint",
		Doc:  "an awk loop of a million integer additions and remainders: the interpreter, branches, loads",
		Fn:   `awk 'BEGIN { for(i = 0; i < 1000000; i++) s += i % 7; print s }'`,
		Want: "2999997",
		Work: 1, Unit: "M iterations",
	},
	{
		Name: "awkfp",
		Doc:  "an awk loop summing 400000 square roots: floating point",
		Fn:   `awk 'BEGIN { for(i = 1; i <= 400000; i++) s += sqrt(i); printf "%.3f\n", s }'`,
		Want: "168655124.562",
		Work: 0.4, Unit: "M sqrt",
	},
	{
		Name: "string",
		Doc:  "awk doubles two strings to 16 MiB and compares them: malloc, memmove, memcmp",
		Fn:   `awk 'BEGIN { s = t = "0123456789abcdef"; while(length(s) < 2^24) s = s s; while(length(t) < 2^24) t = t t; print length(s), (s == t? "same": "differ") }'`,
		Want: "16777216 same",
		Work: 2 * 16, Unit: "MiB",
	},
	{
		Name: "memset",
		Doc:  "dd reads 1 GiB of /dev/zero a MiB at a time: the kernel's memset into user pages",
		Fn:   `dd -if /dev/zero -of /dev/null -bs 1048576 -count 1024 >[2]/dev/null`,
		Work: 1024, Unit: "MiB",
	},
	{
		Name: "pipe",
		Doc:  "256 MiB through a pipe between two dd, 64 KiB at a time: copies and switches",
		Fn:   `dd -if /dev/zero -bs 65536 -count 4096 >[2]/dev/null | dd -of /dev/null -bs 65536 >[2]/dev/null`,
		Work: 256, Unit: "MiB",
	},
	{
		Name: "syscall",
		Doc:  "dd copies 200000 bytes one at a time: 600000 reads, errstrs and writes",
		Fn:   `dd -if /dev/zero -of /dev/null -bs 1 -count 200000 >[2]/dev/null`,
		Work: 600000, Unit: "syscall", Per: true,
	},
	{
		Name: "fork",
		Doc:  "rc forks 200 subshells and waits for each: fork, exit, wait (on all harts, 100 times slower than on one, on 9maxion and 9bvf in December 2026)",
		Fn:   `l=(0 1 2 3 4 5 6 7 8 9); for(i in 0 1) for(j in $l) for(k in $l) @{ x=$k }`,
		Work: 200, Unit: "fork", Per: true,
	},
}

// Select returns the benchmarks named, or all of them.
func Select(names []string) ([]Bench, error) {
	if len(names) == 0 {
		return Benches, nil
	}
	var r []Bench
	for _, n := range names {
		b, ok := find(Benches, n)
		if !ok {
			return nil, fmt.Errorf("no benchmark %s", n)
		}
		r = append(r, b)
	}
	return r, nil
}

// fnName is the rc function that runs b.
func fnName(b Bench) string { return "b_" + strings.ReplaceAll(b.Name, "-", "_") }

// Prelude are the lines that define the functions and describe the
// system: its CPU and harts.  A copy is a new rc, so that $pid is its
// own; it finds the function to run in $bf and its hart in $bh, which
// it gets in its environment, as it does the functions.
func Prelude(bs []Bench) []string {
	l := []string{
		"harts=`{awk '{ print $1 }' /dev/sysstat}",
		"fn on { rfork e; bh=$1 bf=$2 rc -c 'echo wired $bh >/proc/$pid/ctl; $bf' }",
		"fn one { on 0 $1 }",
		"fn all { for(h in $harts) { on $h $1 & }; wait }",
		"fn wiredon { s0=`{awk '{ print $4 }' /dev/sysstat}; t0=`{cat /dev/time}; @{ on $1 b_wired }; t1=`{cat /dev/time}; echo BENCH-WIRED $1 $t0(2) $t1(2) `{awk -v 's='^$\"s0 'BEGIN { split(s, a, \" \") } { d = $4 - a[NR]; if(d > m) { m = d; c = $1 } } END { print c }' /dev/sysstat} }",
		"fn wiredall { s0=`{awk '{ print $4 }' /dev/sysstat}; t0=`{cat /dev/time}; all b_wired; t1=`{cat /dev/time}; echo BENCH-WIRED all $t0(2) $t1(2) `{awk -v 's='^$\"s0 'BEGIN { split(s, a, \" \") } $4 - a[NR] >= 40000 { n++ } END { print n+0 }' /dev/sysstat} }",
		"fn b_wired { dd -if /dev/zero -of /dev/null -bs 1 -count 20000 >[2]/dev/null }",
		"fn bench { if(~ $1 one) n=1; if not n=$#harts; echo BENCH-START $2 $1; t0=`{cat /dev/time}; o=`{$1 $3}; t1=`{cat /dev/time}; echo BENCH $2 $1 $n $t0(2) $t1(2) $o }",
		"echo BENCH-CPU `{cat /dev/cputype}; echo BENCH-NCPU $#harts",
	}
	for _, b := range bs {
		l = append(l, "fn "+fnName(b)+" { "+b.Fn+" }")
	}
	return l
}

// Calls are the lines that check the wiring and run the benchmarks:
// each on one hart, then each on all.
func Calls(bs []Bench) []string {
	l := []string{"wiredon 0", "wiredon $harts($#harts)", "wiredall"}
	for _, mode := range []string{One, All} {
		for _, b := range bs {
			if mode == One || !b.OneOnly {
				l = append(l, "bench "+mode+" "+b.Name+" "+fnName(b))
			}
		}
	}
	return l
}

// Script is the whole rc script, for a file.
func Script(bs []Bench) string {
	return strings.Join(append(append(Prelude(bs), Calls(bs)...), "echo BENCH-DONE"), "\n") + "\n"
}
