package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"bvflab/internal/bench"
)

// runBench is `nix bench`: the benchmarks' script, their list,
// and the comparison of two runs' results.
//
//	nix bench -list
//	nix bench -script [bench ...]
//	nix bench -show a.json
//	nix bench -compare [-mhz a,b] a.json b.json
//
// The runs themselves are nix etsoc1 -bench and nix boot -bench.
func runBench(args []string) error {
	fl := flag.NewFlagSet("bench", flag.ExitOnError)
	list := fl.Bool("list", false, "list the benchmarks and what they measure")
	script := fl.Bool("script", false, "print the rc script of the benchmarks named, all if none are")
	show := fl.Bool("show", false, "print the results in file")
	compare := fl.Bool("compare", false, "compare the results in two files: how many times faster the first is")
	mhz := fl.String("mhz", "", "the two systems' clock rates, `a,b` MHz, for those /dev/cputype gives as 0 (the BeagleV-Fire's U54s run at 600)")
	fl.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: nix bench -list | -script [bench ...] | -show a.json | -compare [-mhz a,b] a.json b.json\n")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	switch {
	case *list:
		for _, b := range bench.Benches {
			fmt.Printf("%s\t%s\n", b.Name, b.Doc)
		}
	case *script:
		bs, err := bench.Select(fl.Args())
		if err != nil {
			return err
		}
		fmt.Print(bench.Script(bs))
	case *show && fl.NArg() == 1:
		r, err := loadRun(fl.Arg(0))
		if err != nil {
			return err
		}
		bench.Print(os.Stdout, r)
	case *compare && fl.NArg() == 2:
		a, err := loadRun(fl.Arg(0))
		if err != nil {
			return err
		}
		b, err := loadRun(fl.Arg(1))
		if err != nil {
			return err
		}
		if *mhz != "" {
			var ma, mb int
			if n, _ := fmt.Sscanf(*mhz, "%d,%d", &ma, &mb); n != 2 {
				return fmt.Errorf("-mhz %s: want a,b", *mhz)
			}
			a.SetMHz(ma)
			b.SetMHz(mb)
		}
		bench.Compare(os.Stdout, a, b)
	default:
		fl.Usage()
		os.Exit(2)
	}
	return nil
}

func loadRun(path string) (*bench.Run, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r bench.Run
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// saveBench parses the benchmarks' results from a console, prints them
// and writes them to out as JSON.
func saveBench(lines []bench.Line, bs []bench.Bench, target, kernel, out string) error {
	r, err := bench.Parse(lines, bs)
	if err != nil {
		return err
	}
	r.Target, r.Kernel, r.Date = target, kernel, time.Now().UTC()
	bench.Print(os.Stdout, r)
	b, err := json.MarshalIndent(r, "", "\t")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	for _, res := range r.Results {
		if res.Err != "" {
			return fmt.Errorf("%s: %s", res.Name, res.Err)
		}
	}
	return nil
}
