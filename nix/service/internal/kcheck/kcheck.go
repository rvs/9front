// Package kcheck has the checks of the kernel's behaviour that the
// console tests share: the commands to type at the shell of a booted
// kernel and what they must print.  qtest runs them on QEMU's machines
// and etsoc1 on the ET-SoC-1 card.
package kcheck

import (
	"fmt"
	"strings"

	"bvflab/internal/expect"
)

// Longline types a 400-byte line and prints its length: the console
// takes it whole.
var Longline = "echo " + func() string {
	var b strings.Builder
	for i := range 100 {
		fmt.Fprintf(&b, "a%03d", i)
	}
	return b.String()
}() + ` | awk '{ print "len", length($0) }'`

// DTBMagic prints the first bytes of the device tree the kernel got.
const DTBMagic = `xd -b '#P/dtb' | sed 1q`

// Busy runs eight processes making system calls and checks that the
// n harts all did some.  The braces around sys & matter: without them
// rc runs the whole loop in one background process.  Reading
// /dev/random first waits out the randomseed kproc, which keeps one
// hart busy until the generator is seeded.
func Busy(c *expect.C, n int) {
	c.Run(`dd -if /dev/random -of /dev/null -bs 8 -count 1 >[2]/dev/null`)
	c.Run(`fn sys { dd -if /dev/zero -of /dev/null -bs 1 -count 20000 >[2]/dev/null }`)
	c.Has(`{for(i in 1 2 3 4 5 6 7 8) {sys &}; wait} ; awk '$4 > 20000 { n++ } END { print "busy", n+0, "of", NR }' /dev/sysstat`,
		fmt.Sprintf("busy %d of %d", n, n))
}

// ForkWake forks 20 times wired to hart 0, then n copies of that at
// once, each wired to its own hart, three times, and wants the copies
// to take less than ten times as long as one.  Reading /dev/random
// first waits out the randomseed kproc: while it runs, idle harts spin
// instead of sleeping and miss no wakeups.
func ForkWake(c *expect.C, n int) {
	var h []string
	for i := range n {
		h = append(h, fmt.Sprint(i))
	}
	c.Run(`dd -if /dev/random -of /dev/null -bs 8 -count 1 >[2]/dev/null`)
	c.Run(`fn fk { for(i in 1 2 3 4) for(j in 1 2 3 4 5) @{ x=$i } }`)
	c.Run(`fn on { rfork e; bh=$1 bf=$2 rc -c 'echo wired $bh >/proc/$pid/ctl; $bf' }`)
	c.Run(`fn all { for(h in ` + strings.Join(h, " ") + `) { on $h fk & }; wait }`)
	c.Run("fn t { x=`{cat /dev/time}; echo $x(2) }")
	c.Run("fn w { echo `{t; on 0 fk; t; all; t} }")
	c.Has(`{w; w; w} | awk '{ r = ($3-$2)/($2-$1); print "ratio", r; if(r > m) m = r } END { if(m < 10) print "forks scale" }'`, "forks scale")
}

// Regs writes a byte with SPP set over the second byte of a sleeping
// process's sstatus in its /proc/n/regs, then waits for the process:
// if the kernel took the byte, the sleep would return to supervisor
// mode at a user address.
func Regs(c *expect.C) {
	c.Has(`sleep 3 & sleep 1; awk 'BEGIN { printf "%c", 1 }' | dd -of /proc/$apid/regs -bs 1 -oseek 257 -count 1 -trunc 0 >[2=1]; wait; echo sleep done`,
		"1+0 records out", "sleep done")
}

// FPSwitch runs eight floating point sums at once; all must be exact.
func FPSwitch(c *expect.C) {
	c.Run(`fn fsum { awk 'BEGIN { for(i = 1; i <= 200000; i++) s += sqrt(i); printf "%.3f\n", s }' }`)
	c.Has(`{for(i in 1 2 3 4 5 6 7 8) {fsum &}; wait} | awk '$1 == "59628702.799" { n++ } END { print "fp", n+0, "of", NR }'`, "fp 8 of 8")
}
