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
	"time"

	"bvflab/internal/bench"
	"bvflab/internal/board"
	"bvflab/internal/config"
	"bvflab/internal/kernelimg"
	"bvflab/internal/lab"
	"bvflab/internal/power"
	"bvflab/internal/serial"
	"bvflab/internal/stage"
)

// boot runs one local kernel on the board, without GitHub.
func boot(args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	cfgPath := fs.String("config", "/etc/bvf-lab/config.json", "configuration `file`")
	rawPath := fs.String("raw", "", "write the job's console bytes to `file`")
	bootArgs := fs.String("bootargs", "", "override boot_args")
	recoverOnly := fs.Bool("recover", false, "only power-cycle the board into Linux")
	userland := fs.String("userland", "", "through the agent, boot on a root of `tarball` over the commit and run its tests")
	sha := fs.String("sha", "", "the userland's commit")
	benchOut := fs.String("bench", "", "with -userland, run the benchmarks named instead of the tests, all if none are, and write the results to `file`.json")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: nix boot [flags] kernel\n       nix boot -userland tarball -sha commit -bench file.json kernel [bench ...]\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 && !*recoverOnly && (*benchOut == "" || fs.NArg() < 1) {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if *bootArgs != "" {
		if cfg.Agent != "" {
			return fmt.Errorf("-bootargs cannot reach the agent: set boot_args in its config")
		}
		cfg.BootArgs = *bootArgs
	}
	if (*userland == "") != (*sha == "") || (*userland != "" && cfg.Agent == "") {
		return fmt.Errorf("-userland and -sha go together, and need an agent")
	}
	if *benchOut != "" && *userland == "" {
		return fmt.Errorf("-bench needs -userland: the benchmarks run on the root")
	}
	var bs []bench.Bench
	if *benchOut != "" {
		if bs, err = bench.Select(fs.Args()[1:]); err != nil {
			return err
		}
	}
	l, err := lock(cfg)
	if err != nil {
		return err
	}
	defer l.Close()
	var b lab.Board
	if cfg.Agent != "" {
		b = agentClient(cfg, journal())
	} else {
		lb, closeBoard, err := openBoard(cfg)
		if err != nil {
			return err
		}
		defer closeBoard()
		b = lb
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *recoverOnly {
		ok, why := b.Recover(ctx)
		if !ok {
			return fmt.Errorf("board did not come up in Linux: %s", why)
		}
		fmt.Println("board is up in Linux")
		return nil
	}

	kern, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := kernelimg.Validate(kern); err != nil {
		return err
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
	j := board.Job{Nonce: nonce(), Kernel: kern, RawLog: raw, SHA: *sha}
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
		fmt.Printf("board unhealthy: %s\n", r.Health)
	}
	if bs != nil {
		lines := make([]bench.Line, len(r.Lines))
		for i, l := range r.Lines {
			lines[i] = bench.Line{At: l.At, Text: l.Text}
		}
		return saveBench(lines, bs, "bvf", fs.Arg(0), *benchOut)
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

func openBoard(cfg *config.Config) (*board.Board, func(), error) {
	port, err := serial.Open(cfg.Serial, cfg.Baud)
	if err != nil {
		return nil, nil, err
	}
	b := &board.Board{
		Config:  cfg.Board(),
		Power:   &power.Systemd{Unit: cfg.PowerUnit},
		Console: port,
		Stager:  boardSSH(cfg),
	}
	return b, func() { port.Close() }, nil
}

func boardSSH(cfg *config.Config) *stage.SSH {
	return &stage.SSH{
		Host:       cfg.BoardHost,
		Key:        cfg.SSHKey,
		KnownHosts: cfg.KnownHosts,
		Timeout:    2 * time.Minute,
		Retries:    6,
		RetryDelay: 10 * time.Second,
	}
}

func nonce() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
