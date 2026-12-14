package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"bvflab/internal/bench"
	"bvflab/internal/boot"
	"bvflab/internal/config"
	"bvflab/internal/target"
)

// runBoot runs one local kernel on a target, without GitHub.
func runBoot(args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	cfgPath := fs.String("config", "/etc/bvf-lab/config.json", "configuration `file`")
	name := fs.String("target", config.Board, "boot on `target`, one of those that -list shows")
	list := fs.Bool("list", false, "list the targets of the configuration and their styles of boot, and exit")
	rawPath := fs.String("raw", "", "write the job's console bytes to `file`")
	bootArgs := fs.String("bootargs", "", "kernel command line instead of the target's")
	recoverOnly := fs.Bool("recover", false, "only bring the target to rest: power-cycle the board into Linux, say")
	userland := fs.String("userland", "", "boot on the root in `tarball`; the board's agent also runs its tests")
	benchOut := fs.String("bench", "", "with -userland, run the benchmarks named instead of the tests, all if none are, and write the results to `file`.json")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: nixy boot [flags] kernel\n       nixy boot -userland tarball -bench file.json kernel [bench ...]\n       nixy boot -list\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if !*list && fs.NArg() != 1 && !*recoverOnly && (*benchOut == "" || fs.NArg() < 1) {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if *list {
		for _, i := range target.List(cfg) {
			fmt.Printf("%s\t%s\t%s\n", i.Name, i.Style, i.Doc)
		}
		return nil
	}
	t, err := target.Find(cfg, *name, journal())
	if err != nil {
		return err
	}
	switch {
	case *bootArgs != "" && !t.BootArgs:
		return fmt.Errorf("-bootargs cannot reach %s: set boot_args where it is configured, for an agent in its config", t.Name)
	case *userland != "" && !t.Userland:
		return fmt.Errorf("-userland needs a target that boots on a root: a qemu one, or the board through an agent")
	case *benchOut != "" && *userland == "":
		return fmt.Errorf("-bench needs -userland: the benchmarks run on the root")
	case *benchOut != "" && !t.Script:
		return fmt.Errorf("-bench needs a target that runs scripts: the board through an agent")
	}
	var bs []bench.Bench
	if *benchOut != "" {
		if bs, err = bench.Select(fs.Args()[1:]); err != nil {
			return err
		}
	}
	if t.Lock != "" {
		l, err := target.Lock(t.Lock, t.Name)
		if err != nil {
			return err
		}
		defer l.Close()
	}
	b, closeTarget, err := t.Open()
	if err != nil {
		return err
	}
	defer closeTarget()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *recoverOnly {
		ok, why := b.Recover(ctx)
		if !ok {
			return fmt.Errorf("%s did not come up: %s", t.Name, why)
		}
		fmt.Printf("%s is ready\n", t.Name)
		return nil
	}

	kern, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	if t.Check != nil {
		if err := t.Check(kern); err != nil {
			return err
		}
	}
	var raw io.Writer
	if *rawPath != "" {
		f, err := os.Create(*rawPath)
		if err != nil {
			return err
		}
		defer f.Close()
		raw = f
	}
	j := boot.Job{Nonce: nonce(), Kernel: kern, RawLog: raw, BootArgs: *bootArgs}
	if *userland != "" {
		if j.Userland, err = os.ReadFile(*userland); err != nil {
			return err
		}
	}
	if bs != nil {
		j.Script = []byte(bench.Script(bs))
	}
	r, err := b.Run(ctx, j)
	for _, l := range r.Lines {
		fmt.Printf("%9.3f %s\n", l.At.Seconds(), l.Text)
	}
	if err != nil {
		return err
	}
	fmt.Printf("verdict: %v (stage %v) after %v: %s\n", r.Verdict, r.Stage, r.Duration, r.Reason)
	if !r.Healthy {
		fmt.Printf("%s unhealthy: %s\n", t.Name, r.Health)
	}
	if bs != nil {
		lines := make([]bench.Line, len(r.Lines))
		for i, l := range r.Lines {
			lines[i] = bench.Line{At: l.At, Text: l.Text}
		}
		return bench.Save(os.Stdout, lines, bs, t.Name, fs.Arg(0), *benchOut)
	}
	return nil
}

func loadLocal(path string) (*config.Config, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b = []byte("{}")
	} else if err != nil {
		return nil, err
	}
	return config.ParseLocal(b)
}

func nonce() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
