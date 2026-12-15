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
	"strings"
	"syscall"
	"text/tabwriter"

	"nixy/internal/bench"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/serial"
	"nixy/internal/target"
)

// runBoot runs one local kernel on a target, without GitHub.
func runBoot(args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	cfgPath := fs.String("config", "/etc/nixy/config.json", "configuration `file`")
	name := fs.String("target", config.Board, "boot on `target`, one of those that -list shows")
	list := fs.Bool("list", false, "list the targets of the configuration and their styles of boot, and exit")
	rawPath := fs.String("raw", "", "write the job's console bytes to `file`")
	bootArgs := fs.String("bootargs", "", "kernel command line instead of the target's")
	recoverOnly := fs.Bool("recover", false, "only bring the target to rest: power-cycle the board into Linux, say")
	userland := fs.String("userland", "", "boot on the root in `tarball`; the board's agent also runs its tests")
	benchOut := fs.String("bench", "", "with -userland, run the benchmarks named instead of the tests, all if none are, and write the results to `file`.json")
	attach := fs.Bool("i", false, "give the console to the terminal, to type at, instead of judging it; ^] leaves")
	set := map[string]string{}
	help := false
	fs.Func("set", "set the target's `key=value`, over its configuration; help lists the keys", func(s string) error {
		if s == "help" {
			help = true
			return nil
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return fmt.Errorf("%q is not key=value", s)
		}
		set[k] = v
		return nil
	})
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: nixy boot [flags] [kernel]\n       nixy boot -userland tarball -bench file.json kernel [bench ...]\n       nixy boot -list\n       nixy boot [-target name] -set help\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if (fs.NArg() > 1 && *benchOut == "") || (*benchOut != "" && fs.NArg() < 1) {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if *list {
		printList(os.Stdout, target.List(cfg))
		return nil
	}
	if help {
		keys, err := target.Keys(cfg, *name)
		if err != nil {
			return err
		}
		printKeys(os.Stdout, keys)
		return nil
	}
	t, err := target.Find(cfg, *name, set, journal())
	if err != nil {
		return err
	}
	switch {
	case fs.NArg() == 0 && !*recoverOnly && !t.Kernel:
		return fmt.Errorf("%s has no kernel of its own: name one", t.Name)
	case *attach && !t.Typed:
		return fmt.Errorf("-i needs a console to type at, and that of %s is not", t.Name)
	case *attach && (*recoverOnly || *benchOut != "" || *rawPath != ""):
		return fmt.Errorf("-i takes no -recover, -bench or -raw: the console is the terminal's")
	case !*attach && !*recoverOnly && t.Attended != "":
		return fmt.Errorf("%s needs -i: %s", t.Name, t.Attended)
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
	b, closeTarget, err := t.Open(*attach)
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

	var kern []byte
	if fs.NArg() > 0 {
		if kern, err = os.ReadFile(fs.Arg(0)); err != nil {
			return err
		}
	}
	if kern != nil && t.Check != nil {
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
	if *attach {
		return console(ctx, b.(boot.Machine), j, t.Name)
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

// console boots job on m, with the terminal as its console.
func console(ctx context.Context, m boot.Machine, job boot.Job, name string) error {
	if restore, err := serial.Raw(os.Stdin); err == nil {
		defer restore()
	}
	fmt.Fprintf(os.Stderr, "nixy: the console of %s; ^] leaves\r\n", name)
	err := boot.Attach(ctx, m, job, boot.Terminal{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
	// What a kernel's terminal modes, kitty's among them, left set.
	os.Stdout.WriteString(resetTerminal)
	return err
}

// resetTerminal undoes what a console may have done to the terminal:
// kitty's keyboard, paste, focus and mouse modes, a hidden cursor, no
// line wrap, the alternate screen.
const resetTerminal = "\033[<u\033[?2048l\033[?2004l\033[?1004l\033[?1016l\033[?1006l\033[?1003l\033[?7h\033[?25h\033[?1049l"

// printList lists targets, with their styles, for -list.
func printList(w io.Writer, targets []target.Info) {
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	for _, i := range targets {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", i.Name, i.Style, i.Doc)
	}
	tw.Flush()
}

// printKeys lists keys, with their values, for -set help.
func printKeys(w io.Writer, keys []config.Key) {
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	for _, k := range keys {
		v := k.Value
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", k.Name, k.Type, v, k.Doc)
	}
	tw.Flush()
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
