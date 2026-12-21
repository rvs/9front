package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"nixy/internal/bench"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/ninep"
	"nixy/internal/serial"
	"nixy/internal/target"
)

// runBoot runs one local kernel on a target, without GitHub.
func runBoot(args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	name := fs.String("target", "", "boot on `target`, one of those that -list shows; the configuration's target")
	list := fs.Bool("list", false, "list the targets of the configuration and their styles of boot, or with -check the profile's checks, and exit")
	profile := fs.String("check", "", "run the checks of `profile` at the console, those named after the kernel or all, instead of judging it by markers; -list shows them")
	rawPath := fs.String("raw", "", "write the job's console bytes to `file`")
	bootArgs := fs.String("bootargs", "", "kernel command line instead of the target's")
	recoverOnly := fs.Bool("recover", false, "only bring the target to rest: power-cycle the board into Linux, say")
	userland := fs.String("userland", "", "boot on the root in `tarball`; the board's agent also runs its tests")
	benchOut := fs.String("bench", "", "run the benchmarks named instead of the tests, all if none are, and write the results to `file`.json: at the console, or with -userland on the root")
	ownRoot := fs.Bool("ownroot", false, "with a 9p:// kernel, boot on the target's own root, not on the tree of its server")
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
		fmt.Fprintf(fs.Output(), "usage: nixy boot [flags] [kernel | 9p://host[:port]/path]\n       nixy boot -check profile [flags] kernel [check ...]\n       nixy boot [-userland tarball] -bench file.json [flags] kernel [bench ...]\n       nixy boot -list\n       nixy boot [-target name] -check profile -list\n       nixy boot [-target name] -set help\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if (fs.NArg() > 1 && *benchOut == "" && *profile == "") || ((*benchOut != "" || *profile != "") && fs.NArg() < 1 && !*list) {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if *list && *profile == "" {
		printList(os.Stdout, target.List(cfg))
		return nil
	}
	if *name == "" {
		if *name = cfg.Target; *name == "" {
			return fmt.Errorf("no -target, and %s names no target", *cfgPath)
		}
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
	var checks []boot.Check
	if *profile != "" {
		if t.Checks == nil {
			return fmt.Errorf("-check needs a target with checks: an etsoc1 one")
		}
		if checks, err = t.Checks(*profile); err != nil {
			return err
		}
		if *list {
			printChecks(os.Stdout, checks)
			return nil
		}
		if checks, err = boot.SelectChecks(checks, fs.Args()[1:]); err != nil {
			return err
		}
	}
	atConsole := *benchOut != "" && *userland == "" && t.Bench != nil
	switch {
	case fs.NArg() == 0 && !*recoverOnly && !t.Kernel:
		return fmt.Errorf("%s has no kernel of its own: name one", t.Name)
	case *attach && !t.Typed:
		return fmt.Errorf("-i needs a console to type at, and that of %s is not", t.Name)
	case *attach && (*recoverOnly || *benchOut != "" || *rawPath != "" || *profile != ""):
		return fmt.Errorf("-i takes no -recover, -bench, -check or -raw: the console is the terminal's")
	case *profile != "" && (*recoverOnly || *benchOut != "" || *userland != ""):
		return fmt.Errorf("-check takes no -recover, -bench or -userland")
	case !*attach && !*recoverOnly && t.Attended != "":
		return fmt.Errorf("%s needs -i: %s", t.Name, t.Attended)
	case *bootArgs != "" && !t.BootArgs:
		return fmt.Errorf("-bootargs cannot reach %s: set boot_args where it is configured, for an agent in its config", t.Name)
	case *userland != "" && !t.Userland:
		return fmt.Errorf("-userland needs a target that boots on a root: a qemu one, or the board through an agent")
	case *benchOut != "" && *userland == "" && !atConsole:
		return fmt.Errorf("-bench needs -userland: the benchmarks of %s run on the root", t.Name)
	case *benchOut != "" && !atConsole && !t.Script:
		return fmt.Errorf("-bench needs a target that runs scripts: the board through an agent")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var kern []byte
	var netRoot *ninep.URL
	if fs.NArg() > 0 && !*recoverOnly {
		if kern, netRoot, err = readKernel(ctx, fs.Arg(0), t, !*ownRoot && *bootArgs == "" && *userland == ""); err != nil {
			return err
		}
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
	b, closeTarget, err := t.Open(*attach || checks != nil || atConsole)
	if err != nil {
		return err
	}
	defer closeTarget()
	if *recoverOnly {
		ok, why := b.Recover(ctx)
		if !ok {
			return fmt.Errorf("%s did not come up: %s", t.Name, why)
		}
		fmt.Printf("%s is ready\n", t.Name)
		return nil
	}

	if kern != nil && t.Check != nil {
		use := target.Judged
		switch {
		case *attach:
			use = target.Attended
		case checks != nil || atConsole:
			use = target.Checked
		}
		if err := t.Check(kern, use); err != nil {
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
	if netRoot != nil {
		j.NetRoot, j.RootSpec = netRoot.Host, netRoot.Aname
	}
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
	if atConsole {
		lines := bench.NewLines()
		if err := runChecks(ctx, b.(boot.Machine), j, t.Bench(bs), tee(raw, lines)); err != nil {
			return err
		}
		return bench.Save(os.Stdout, lines.Lines(), bs, t.Name, fs.Arg(0), *benchOut)
	}
	if checks != nil {
		fmt.Printf("check profile: %s\n", *profile)
		return runChecks(ctx, b.(boot.Machine), j, checks, raw)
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

// readKernel reads the kernel: a file, or the file that a 9p:// URL
// names on its server.  For a URL, netRoot is the tree, with the
// server's IPv4 address as its host, if the kernel is to mount it as
// its root, which root asks: the target must be able to, and the
// server must be on 9P's port, the only one that the kernel's tcp boot
// dials.
func readKernel(ctx context.Context, name string, t *target.Target, root bool) (kern []byte, netRoot *ninep.URL, err error) {
	if !ninep.IsURL(name) {
		kern, err = os.ReadFile(name)
		if scheme, _, ok := strings.Cut(name, "://"); ok && err != nil && !strings.Contains(scheme, "/") {
			err = fmt.Errorf("%w: a kernel is a file or 9p://host[:port]/path, not %s://", err, scheme)
		}
		return kern, nil, err
	}
	u, err := ninep.Parse(name)
	if err != nil {
		return nil, nil, err
	}
	fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if kern, err = ninep.Fetch(fctx, u); err != nil {
		return nil, nil, err
	}
	if len(kern) == 0 {
		return nil, nil, fmt.Errorf("%s is empty", u)
	}
	switch {
	case !root:
		return kern, nil, nil
	case !t.NetRoot:
		fmt.Fprintf(os.Stderr, "nixy: %s cannot mount a root over the network; booting %s on its own\n", t.Name, u)
		return kern, nil, nil
	case u.Port != ninep.Port:
		fmt.Fprintf(os.Stderr, "nixy: the kernel mounts a root from port %d only; booting %s on the root of %s\n", ninep.Port, u, t.Name)
		return kern, nil, nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(fctx, "ip4", u.Host)
	if err != nil || len(ips) == 0 {
		return nil, nil, fmt.Errorf("%s: no IPv4 address for the kernel to mount its root from: %v", u, err)
	}
	u.Host = ips[0].Unmap().String()
	spec := ""
	if u.Aname != "" {
		spec = " " + u.Aname
	}
	fmt.Fprintf(os.Stderr, "nixy: booting %s on the root of tcp!%s!%d%s\n", name, u.Host, ninep.Port, spec)
	return kern, &u, nil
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

// runChecks boots job on m, runs checks at its console and reports
// each; log, if not nil, gets the console.  The error says which checks
// did not pass.
func runChecks(ctx context.Context, m boot.Machine, job boot.Job, checks []boot.Check, log io.Writer) error {
	start := time.Now()
	pass, failed := 0, []string(nil)
	_, err := boot.RunChecks(ctx, m, job, checks, log, func(r boot.Result) {
		switch {
		case r.Err == nil:
			fmt.Printf("PASS %s (%v)\n", r.Name, time.Since(start).Round(time.Second))
			pass++
		case r.Err == boot.ErrNotRun:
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
	if failed != nil {
		return fmt.Errorf("%d passed, failed or not run: %s", pass, strings.Join(failed, " "))
	}
	fmt.Printf("%d passed\n", pass)
	return nil
}

// tee is a writer to those of ws that are not nil.
func tee(ws ...io.Writer) io.Writer {
	var l []io.Writer
	for _, w := range ws {
		if w != nil {
			l = append(l, w)
		}
	}
	return io.MultiWriter(l...)
}

// printChecks lists checks, for -check's -list.
func printChecks(w io.Writer, checks []boot.Check) {
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	for _, c := range checks {
		fmt.Fprintf(tw, "%s\t%s\n", c.Name, c.Doc)
	}
	tw.Flush()
}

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

func nonce() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
