package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"bvflab/internal/qemutest"
)

// runQemuTest is the CI's qemutest.sh: `nix qemutest [-o dir]
// [-j n] [-list] kernel [test ...]` boots a riscv64 kernel in QEMU once
// per test and drives its console.  It exits 1 if any test fails.
func runQemuTest(args []string) error {
	fl := flag.NewFlagSet("qemutest", flag.ExitOnError)
	out := fl.String("o", "qemutest.out", "directory for the logs, one NAME.log per test")
	jobs := fl.Int("j", 1, "tests to run at once")
	list := fl.Bool("list", false, "list the tests and what they show")
	fl.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: nix qemutest [-o dir] [-j n] kernel [test ...]\n       nix qemutest -list\n")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	if *list {
		for _, t := range qemutest.Tests {
			fmt.Printf("%s\t%s\n", t.Name, t.Doc)
		}
		return nil
	}
	if fl.NArg() < 1 {
		fl.Usage()
		os.Exit(2)
	}
	kernel, err := filepath.Abs(fl.Arg(0))
	if err != nil {
		return err
	}
	if _, err := os.Stat(kernel); err != nil {
		return err
	}
	var names []string
	for _, n := range fl.Args()[1:] {
		names = append(names, strings.TrimSuffix(n, ".t"))
	}
	tests, err := qemutest.Select(kernel, names)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pass, failed := 0, []string(nil)
	qemutest.RunAll(ctx, tests, kernel, *out, *jobs, func(r qemutest.Result) {
		if r.Err == nil {
			fmt.Printf("PASS %s\n", r.Name)
			pass++
		} else {
			fmt.Printf("FAIL %s: %v\n", r.Name, r.Err)
			failed = append(failed, r.Name)
		}
	})
	if failed == nil {
		fmt.Printf("%d passed\n", pass)
		return nil
	}
	fmt.Printf("%d passed, failed: %s\n", pass, strings.Join(failed, " "))
	os.Exit(1)
	return nil
}
