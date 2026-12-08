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

	"bvflab/internal/agent"
	"bvflab/internal/config"
	"bvflab/internal/sshcmd"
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
	cfgPath := fs.String("config", "/etc/bvf-lab/config.json", "configuration `file`")
	fs.Parse(args)
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.SpoolDir, 0750); err != nil {
		return err
	}
	l, err := lock(cfg)
	if err != nil {
		return err
	}
	defer l.Close()
	b, closeBoard, err := openBoard(cfg)
	if err != nil {
		return err
	}
	defer closeBoard()
	log := journal()
	a := &agent.Agent{
		Spool: &agent.Spool{Dir: cfg.SpoolDir}, Board: b, Check: boardSSH(cfg).Check,
		Poll: 2 * time.Second, BrokenDelay: 15 * time.Minute, Keep: 7 * 24 * time.Hour,
		Now: time.Now, Log: log,
	}
	if cfg.UserlandSource != "" {
		if _, err := agent.Hook("0000000000000000", cfg.UserlandTest); err != nil {
			return fmt.Errorf("config: userland_test: %w", err)
		}
		d := cfg.UserlandDir
		a.Userland = &agent.Userland{
			Roots: &agent.GitRoots{Source: cfg.UserlandSource, Mirror: filepath.Join(d, "mirror.git"),
				Dir: filepath.Join(d, "roots"), Link: filepath.Join(d, "root"), Test: cfg.UserlandTest},
			BootArgs: cfg.UserlandBootArgs, Fail: cfg.UserlandFailures(), Timeout: cfg.UserlandTimeout.D(),
		}
		log.Info("userland tests", "source", cfg.UserlandSource, "root", filepath.Join(d, "root"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("agent", "spool", cfg.SpoolDir)
	err = a.Run(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// remote is the forced command of the controller's key.
func remote(args []string) error {
	fs := flag.NewFlagSet("remote", flag.ExitOnError)
	cfgPath := fs.String("config", "/etc/bvf-lab/config.json", "configuration `file`")
	fs.Parse(args)
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	return agent.Serve(&agent.Spool{Dir: cfg.SpoolDir}, os.Getenv("SSH_ORIGINAL_COMMAND"), os.Stdin, os.Stdout, time.Now())
}

func agentClient(cfg *config.Config, log *slog.Logger) *agent.Client {
	ssh := &sshcmd.Client{Host: cfg.Agent, Key: cfg.AgentKey, KnownHosts: cfg.AgentKnownHosts,
		Timeout: 2 * time.Minute, Retries: 5, RetryDelay: 15 * time.Second}
	if cfg.AgentProxy != "" {
		ssh.Options = []string{"ProxyCommand=" + cfg.AgentProxy}
	}
	return &agent.Client{Remote: ssh, Poll: 10 * time.Second, Timeout: cfg.AgentTimeout.D(),
		HealthWait: 15 * time.Minute, Log: log}
}
