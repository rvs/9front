// Bench is the benchmarks' script, their list, and the comparison of
// two runs' results:
//
//	bench -list
//	bench -script [bench ...]
//	bench -show a.json
//	bench -compare [-mhz a,b] a.json b.json
//
// The runs themselves are nixy boot -bench: at the console of an
// ET-SoC-1 card, and with -userland on the BeagleV-Fire.
package main

import (
	"flag"
	"fmt"
	"os"

	"nixy/internal/bench"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "bench: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fl := flag.NewFlagSet("bench", flag.ExitOnError)
	list := fl.Bool("list", false, "list the benchmarks and what they measure")
	script := fl.Bool("script", false, "print the rc script of the benchmarks named, all if none are")
	show := fl.Bool("show", false, "print the results in file")
	compare := fl.Bool("compare", false, "compare the results in two files: how many times faster the first is")
	mhz := fl.String("mhz", "", "the two systems' clock rates, `a,b` MHz, for those /dev/cputype gives as 0 (the BeagleV-Fire's U54s run at 600)")
	fl.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: bench -list | -script [bench ...] | -show a.json | -compare [-mhz a,b] a.json b.json\n")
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
		r, err := bench.Load(fl.Arg(0))
		if err != nil {
			return err
		}
		bench.Print(os.Stdout, r)
	case *compare && fl.NArg() == 2:
		a, err := bench.Load(fl.Arg(0))
		if err != nil {
			return err
		}
		b, err := bench.Load(fl.Arg(1))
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
