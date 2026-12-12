package etsoc1

import (
	"fmt"
	"strings"
	"time"

	"bvflab/internal/bench"
	"bvflab/internal/expect"
	"bvflab/internal/qemutest"
)

// A Check is one test on the booted card.  The checks share one boot,
// so each starts at the shell's prompt and leaves it there.
type Check struct {
	Name   string
	Doc    string
	Script func(c *expect.C)
}

// The check profiles.
const (
	// ProfileBasic only checks that the kernel starts and gets to the shell.
	ProfileBasic = "basic"
	// ProfileET checks what the Maxion port of 9front must do.
	ProfileET = "et"
)

// BasicChecks are the tests that need nothing of the kernel but a
// bootrc prompt: not its name, load address, clock or features, so
// any 9front kernel for the card passes them.
func BasicChecks() []Check {
	return []Check{{
		Name: "boot",
		Doc:  "OpenSBI starts the kernel, bootrc prompts and !rc starts the shell",
		Script: func(c *expect.C) {
			c.Want("OpenSBI v")
			c.Want("bootargs is")
			c.Send("!rc\r")
			c.Want("% ")
		},
	}}
}

// ChecksFor are the checks of profile for a boot with layout l.
func ChecksFor(l Layout, profile string) ([]Check, error) {
	switch profile {
	case ProfileBasic:
		return BasicChecks(), nil
	case ProfileET:
		return ETChecks(l), nil
	}
	return nil, fmt.Errorf("no etsoc1 check profile %s", profile)
}

// ETChecks are the tests of 9maxion for a boot with layout l, boot
// first, which also needs the Maxion's kernel, address and clock; the
// others are the ones of maxion/*.t in qemutest that the card can run.
func ETChecks(l Layout) []Check {
	n := l.harts()
	r := []Check{
		{
			Name: "boot",
			Doc:  "OpenSBI starts 9maxion in Sv48 at 0x8600000000, the harts come up and bootrc prompts; !rc starts the shell",
			Script: func(c *expect.C) {
				c.Want("OpenSBI v")
				c.Want("maxion: Sv48 active")
				boot := c.Want("bootargs is")
				want := []string{"maxion: kernel 0x8600000000..", "cpu0: 1000MHz Esperanto ET-SoC-1 Maxion", "M memory: "}
				for i := 1; i < n; i++ {
					want = append(want, fmt.Sprintf("cpu%d: hart %d online", i, i))
				}
				for _, w := range want {
					if !strings.Contains(boot, w) {
						c.Fatalf("no %q before the prompt", w)
					}
				}
				c.Send("!rc\r")
				c.Want("% ")
			},
		},
		{
			Name: "cputype",
			Doc:  "each hart is a 1 GHz Esperanto core, and idle harts wake each other with IPIs if there are several",
			Script: func(c *expect.C) {
				var want []string
				for i := range n {
					want = append(want, fmt.Sprintf("cpu %d riscv64 1000", i))
				}
				c.Has(cputype(n), want...)
				idle := "idle wfi, sending IPIs"
				if n == 1 {
					idle = "idle wfi, not sending IPIs"
				}
				c.Has("cat /dev/cputype", "vendor 0x00000000000005e5", idle)
			},
		},
		{
			Name: "dtb",
			Doc:  "the kernel kept the device tree OpenSBI passed it",
			Script: func(c *expect.C) {
				c.Has(qemutest.DTBMagic, "d0 0d fe ed")
			},
		},
		{
			Name: "rtc",
			Doc:  "with no host time sample in the tree, the clock counts from the cold reset",
			Script: func(c *expect.C) {
				c.Has(`cat '#r/rtcctl'`, "cold reset")
			},
		},
		{
			Name: "memory",
			Doc:  "user space gets most of the RAM the tree gives",
			Script: func(c *expect.C) {
				c.Has(userPages(l.Mem()/2/4096), "user ok")
			},
		},
		{
			Name: "regs",
			Doc:  "the kernel keeps a process's sstatus when /proc/n/regs is written",
			Script: func(c *expect.C) {
				qemutest.Regs(c)
			},
		},
		{
			Name: "longline",
			Doc:  "a 400-byte line typed at the console arrives whole",
			Script: func(c *expect.C) {
				c.Has(qemutest.Longline, "len 400")
			},
		},
	}
	if n > 1 {
		r = append(r, Check{
			Name: "smp",
			Doc:  "user processes run on all the harts, not only on cpu0",
			Script: func(c *expect.C) {
				qemutest.Busy(c, n)
			},
		}, Check{
			Name: "forkwake",
			Doc:  "a process readied for an idle hart wakes it: forks on every hart at once are not much slower than on one",
			Script: func(c *expect.C) {
				qemutest.ForkWake(c, n)
			},
		})
	}
	r = append(r, Check{
		Name: "fpswitch",
		Doc:  "processes switched between, and moved between harts, keep their own floating point registers",
		Script: func(c *expect.C) {
			qemutest.FPSwitch(c)
		},
	})
	return r
}

// BenchTimeout bounds each benchmark.
var BenchTimeout = 10 * time.Minute

// Bench is the basic boot check followed by a check that runs the
// benchmarks bs, typing their script a line at a time; bench.Parse
// reads the results from the console.
func Bench(bs []bench.Bench) []Check {
	return []Check{BasicChecks()[0], {
		Name: "bench",
		Doc:  "the benchmarks",
		Script: func(c *expect.C) {
			// one benchmark may be slow: forks on all harts at
			// once are 100 times slower than on one on 9maxion
			c.SetTimeout(BenchTimeout)
			for _, line := range append(bench.Prelude(bs), bench.Calls(bs)...) {
				c.Run(line)
			}
		},
	}}
}

// cputype prints each hart's /dev/cputype, from a process wired to it.
func cputype(n int) string {
	var cpus []string
	for i := range n {
		cpus = append(cpus, fmt.Sprint(i))
	}
	return "for(c in " + strings.Join(cpus, " ") + `) rc -c 'echo wired '$c' >/proc/$pid/ctl; echo cpu '$c' ` + "`" + `{cat /dev/cputype}'`
}

// userPages prints "user ok" if user space has more than min pages.
func userPages(min int64) string {
	return fmt.Sprintf(`awk -F/ '/ user$/ { if($2 > %d) print "user ok"; else print "user", $2 }' /dev/swap`, min)
}

// Select returns the checks named, boot first whether named or not, or
// all of them.
func Select(all []Check, names []string) ([]Check, error) {
	if len(names) == 0 {
		return all, nil
	}
	r := []Check{all[0]}
	for _, n := range names {
		if n == all[0].Name {
			continue
		}
		var found *Check
		for i := range all {
			if all[i].Name == n {
				found = &all[i]
			}
		}
		if found == nil {
			return nil, fmt.Errorf("no check %s", n)
		}
		r = append(r, *found)
	}
	return r, nil
}
