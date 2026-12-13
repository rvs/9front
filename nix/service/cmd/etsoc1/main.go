// Etsoc1 boots 9maxion on the Maxion cores of an Esperanto ET-SoC-1
// PCIe card, from the machine the card's UARTs are plugged into, and
// tests it or measures it there:
//
//	etsoc1 -firmware fw_jump.bin [flags] kernel [check ...]
//	etsoc1 -list [-profile et]
//	etsoc1 -firmware fw_jump.bin -bench out.json [flags] kernel [bench ...]
//
// It runs the checks of a profile, all of them if none are named, on
// the kernel's console in one boot, and exits 1 if a check fails.
// With -bench it runs the benchmarks instead and writes their results,
// which bench compares with another system's.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"bvflab/internal/bench"
	"bvflab/internal/etsoc1"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "etsoc1: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fl := flag.NewFlagSet("etsoc1", flag.ExitOnError)
	host := fl.String("host", "root@esperanto-soc5", "ssh destination of the card's host, which runs et-maxion")
	console := fl.String("console", "/dev/ttyUSB3", "the Maxion's UART")
	sp := fl.String("sp", "/dev/ttyUSB1", "the service processor's UART, logged; empty for none")
	firmware := fl.String("firmware", "", "OpenSBI fw_jump.bin linked at 0x8004200000 (required)")
	all := fl.Bool("all", false, "give 9front all 32 GiB of DRAM, not the GiB it loads in")
	harts := fl.Int("harts", 4, "harts to start, 1 to 4")
	bootargs := fl.String("bootargs", "", "kernel command line instead of the layout's")
	out := fl.String("o", "etsoc1.out", "directory for the logs and the device tree")
	delay := fl.Duration("type-delay", 30*time.Millisecond, "pause after each byte typed")
	timeout := fl.Duration("timeout", 2*time.Minute, "bound on each wait for the console")
	keep := fl.Bool("keep", false, "leave 9front running instead of stopping the Maxion")
	guard := fl.String("guard", "", "sh command that must succeed before the card is used")
	profile := fl.String("profile", etsoc1.ProfileBasic, "checks to run: basic (the kernel boots to the shell) or et (what the Maxion port must do)")
	list := fl.Bool("list", false, "list the profile's checks and what they show")
	benchOut := fl.String("bench", "", "run the benchmarks named instead of the checks, all if none are, and write the results to `file`.json")
	fl.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: etsoc1 -firmware fw_jump.bin [flags] kernel [check ...]\n       etsoc1 -list [-profile et]\n")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	layout := etsoc1.Layout{All: *all, Harts: *harts, BootArgs: *bootargs}
	checks, err := etsoc1.ChecksFor(layout, *profile)
	if err != nil {
		return err
	}
	if *list {
		for _, c := range checks {
			fmt.Printf("%s\t%s\n", c.Name, c.Doc)
		}
		return nil
	}
	if fl.NArg() < 1 || *firmware == "" {
		fl.Usage()
		os.Exit(2)
	}
	if *benchOut == "" {
		fmt.Printf("check profile: %s\n", *profile)
	}
	var bs []bench.Bench
	var lines *bench.Lines
	if *benchOut != "" {
		if *profile != etsoc1.ProfileBasic {
			return fmt.Errorf("-bench boots with the basic profile's check, not %s", *profile)
		}
		if bs, err = bench.Select(fl.Args()[1:]); err != nil {
			return err
		}
		checks, lines = etsoc1.Bench(bs), bench.NewLines()
	} else if checks, err = etsoc1.Select(checks, fl.Args()[1:]); err != nil {
		return err
	}
	kernel, err := os.ReadFile(fl.Arg(0))
	if err != nil {
		return err
	}
	fw, err := os.ReadFile(*firmware)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *guard != "" {
		if b, err := exec.CommandContext(ctx, "sh", "-c", *guard).CombinedOutput(); err != nil {
			return fmt.Errorf("guard: %v: %s", err, strings.TrimSpace(string(b)))
		}
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	src, err := layout.DTS()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out+"/maxion.dts", []byte(src), 0o644); err != nil {
		return err
	}
	dtb, err := layout.DTB(ctx)
	if err != nil {
		return err
	}
	card := &etsoc1.Card{
		Host: *host, Console: *console, SP: *sp,
		TypeDelay: *delay, Timeout: *timeout, Keep: *keep,
	}
	if lines != nil {
		card.Log = lines
	}
	start := time.Now()
	pass, failed := 0, []string(nil)
	_, err = card.Run(ctx, etsoc1.Images{Firmware: fw, Kernel: kernel, DTB: dtb}, checks, *out, func(r etsoc1.Result) {
		switch {
		case r.Err == nil:
			fmt.Printf("PASS %s (%v)\n", r.Name, time.Since(start).Round(time.Second))
			pass++
		case r.Err == etsoc1.ErrNotRun:
			fmt.Printf("SKIP %s\n", r.Name)
			failed = append(failed, r.Name)
		default:
			fmt.Printf("FAIL %s: %v\n", r.Name, r.Err)
			failed = append(failed, r.Name)
		}
	})
	if err != nil {
		return err
	}
	if lines != nil && failed == nil {
		return bench.Save(os.Stdout, lines.Lines(), bs, "maxion", fl.Arg(0), *benchOut)
	}
	if failed == nil {
		fmt.Printf("%d passed\n", pass)
		return nil
	}
	fmt.Printf("%d passed, failed or not run: %s\n", pass, strings.Join(failed, " "))
	os.Exit(1)
	return nil
}
