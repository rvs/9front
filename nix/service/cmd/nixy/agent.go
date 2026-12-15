package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"nixy/internal/agent"
	"nixy/internal/target"
)

func journal() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey && len(groups) == 0 {
				return slog.Attr{} // journald has the time
			}
			return a
		},
	}))
}

// runAgent runs spooled jobs on the board.
func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	fs.Parse(args)
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.SpoolDir, 0750); err != nil {
		return err
	}
	if cfg.Target == "" {
		return fmt.Errorf("config: target is required: the board that the agent boots")
	}
	lab, lock, err := target.Lab(cfg, cfg.Target)
	if err != nil {
		return err
	}
	if lock != "" {
		l, err := target.Lock(lock, cfg.Target)
		if err != nil {
			return err
		}
		defer l.Close()
	}
	b, closeBoard, err := target.Board(lab, false)
	if err != nil {
		return err
	}
	defer closeBoard()
	log := journal()
	a := &agent.Agent{
		Spool: &agent.Spool{Dir: cfg.SpoolDir}, Board: b, Check: target.BoardSSH(lab).Check,
		Poll: 2 * time.Second, BrokenDelay: 15 * time.Minute, Keep: 7 * 24 * time.Hour,
		Now: time.Now, Log: log,
	}
	if _, err := agent.Hook("0000000000000000", cfg.UserlandTest); err != nil {
		return fmt.Errorf("config: userland_test: %w", err)
	}
	// Without the command line that mounts the served root, the
	// agent runs kernel-only jobs only.
	if lab.UserlandArgs != "" {
		d := cfg.UserlandDir
		a.Userland = &agent.Userland{
			Roots:    &agent.TarRoots{Dir: filepath.Join(d, "roots"), Link: filepath.Join(d, "root"), Test: cfg.UserlandTest},
			BootArgs: lab.UserlandArgs, Fail: cfg.UserlandFailures(), Timeout: cfg.UserlandTimeout.D(),
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("agent", "target", cfg.Target, "spool", cfg.SpoolDir, "userland", a.Userland != nil)
	err = a.Run(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// remote is the forced command of the controller's key.
func remote(args []string) error {
	fs := flag.NewFlagSet("remote", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	fs.Parse(args)
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	return agent.Serve(&agent.Spool{Dir: cfg.SpoolDir}, os.Getenv("SSH_ORIGINAL_COMMAND"), os.Stdin, os.Stdout, time.Now())
}
